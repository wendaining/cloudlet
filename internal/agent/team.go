package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

type localChild struct {
	start                                         string
	name, mode, dir, base, commit, answer, branch string
	files                                         []string
	done                                          chan struct{}
	err                                           error
	reviewed                                      bool
	reviewHead                                    string
}

// A team belongs to exactly one claim and one model turn. It never routes by
// project or executor name. Child processes do not receive the API session.
type localTeam struct {
	retained map[string]bool
	ctx      context.Context
	programs programs
	task     apigen.WorkTask
	record   eventSink
	renew    func() error
	mu       sync.Mutex
	children map[string]*localChild
	mail     map[string][]string
	wg       sync.WaitGroup
	decision string
}

func tool(name, desc string, props object) object {
	keys := make([]string, 0, len(props))
	for key := range props {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return object{"type": "function", "name": name, "description": desc, "inputSchema": object{"type": "object", "properties": props, "required": keys, "additionalProperties": false}}
}

func (t *localTeam) tools(name string) []object {
	str := object{"type": "string"}
	tools := []object{
		tool("cloudlet_send", "Send a message to main or a named peer of this task.", object{"name": str, "message": str}),
		tool("cloudlet_inbox", "Read newly received team messages.", object{}),
	}
	if name == "main" {
		tools = append(tools,
			tool("cloudlet_delegate", "Start a local Codex child with a distinct name. Use shared for disjoint changes in the same checkout or worktree for a separate commit. List allowed relative files or directories.", object{"name": str, "task": str, "mode": object{"type": "string", "enum": []string{"shared", "worktree"}}, "files": object{"type": "array", "items": str}}),
			tool("cloudlet_revise", "Continue a previously delivered but unmerged local child commit after a decision. Requires its complete SHA.", object{"name": str, "task": str, "commit": str, "files": object{"type": "array", "items": str}}),
			tool("cloudlet_result", "Wait for a named child and return its result, exact commit and diff.", object{"name": str}),
			tool("cloudlet_review", "Record your review of an isolated child. If approved, verify and merge its exact commit into the current task branch.", object{"name": str, "commit": str, "review": str, "approve": object{"type": "boolean"}}))
	}
	return tools
}

func (t *localTeam) instructions(name string) string {
	common := " Use cloudlet_send and cloudlet_inbox to communicate only with this task's local team. Keep messages, file names and final answers safe for the workspace log. Never include credentials or terminal transcripts. Do not invoke git commit, stage, switch or merge."
	if name != "main" {
		return "You are local child " + name + ". Work only within the assigned paths. Report results to main with the requested JSON status. Do not delegate." + common
	}
	return `You are the lead of the current Cloudlet task. Its instructions and task description define the deliverable and the required collaboration.
When the task explicitly asks you to delegate, delegate before you make any changes. Use the named tools when specified.
Use cloudlet_delegate for a worktree, assigned writable paths, or direct messages. Native subagents can examine the shared checkout.
Do not edit a child's files yourself. Collect its work with cloudlet_result. Read and review the diff before cloudlet_review.
If a required tool is unavailable, report a blocker. Only report done after completing all requested collaboration and verification.
Do not commit changes. The trusted runner owns Git operations.` + common
}

func (r *runner) teamTurn(ctx context.Context, c apigen.WorkClaim, data []byte) (result, error) {
	ctx, cancel := context.WithCancel(ctx)
	team := &localTeam{ctx: ctx, programs: r.programs, task: c.Detail.Task, children: map[string]*localChild{}, mail: map[string][]string{},
		record: func(e apigen.WorkspaceEvent) error { return r.trace(ctx, c, e) },
		renew: func() error {
			_, err := r.api.RenewWorkRun(ctx, r.cfg.ProjectID, c.Run.Id.String(), apigen.RenewWorkRunRequest{LeaseToken: c.LeaseToken})
			return err
		}}
	defer func() { cancel(); team.wg.Wait() }()
	if c.Run.Attempt > 1 {
		history, err := r.api.GetTaskWorkspace(ctx, c.Run.ProjectId, c.Run.TaskId)
		if err != nil {
			return result{}, err
		}
		team.retained = map[string]bool{}
		for _, record := range history.Records {
			if record.Event.Kind == "completed" && record.Event.Parent == "main" && len(record.Event.Detail) == 40 && slices.ContainsFunc(c.Detail.Runs, func(run apigen.WorkRun) bool {
				return run.Id == record.RunId && run.RequestedBy == c.Run.RequestedBy && run.Agent == c.Run.Agent
			}) {
				team.retained[record.Event.Detail] = true
			}
		}
	}
	out, err := r.programs.appTurn(ctx, data, "main", team)
	if err != nil {
		return result{}, err
	}
	team.wg.Wait()
	if team.decision != "" {
		return result{Status: "decision", Summary: "需要确认子任务的合并", Detail: team.decision, NextStep: "请核对任务分支及冲突文件后答复"}, nil
	}
	for _, child := range team.children {
		if child.err != nil {
			return result{}, child.err
		}
		if out.Status == "done" && child.commit != "" && !child.reviewed {
			return result{}, fmt.Errorf("子任务 %s 尚未审查", child.name)
		}
	}
	return out, nil
}

var commitPattern = regexp.MustCompile("^[0-9a-f]{40}$")
var agentNamePattern = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9_-]{0,47}$")

type teamInput struct {
	Name, Message, Task, Mode, Commit, Review string
	Approve                                   bool
	Files                                     []string
}

func (t *localTeam) call(ctx context.Context, caller, op string, raw json.RawMessage) (string, error) {
	var in teamInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return "", err
	}
	if op == "cloudlet_inbox" || op == "cloudlet_send" {
		t.mu.Lock()
		defer t.mu.Unlock()
		if op == "cloudlet_inbox" {
			msg := strings.Join(t.mail[caller], "\n")
			delete(t.mail, caller)
			if msg == "" {
				return "No pending messages.", nil
			}
			return msg, nil
		}
		if in.Name == caller || in.Name != "main" && t.children[in.Name] == nil || strings.TrimSpace(in.Message) == "" || len(in.Message) > 8000 || len(t.mail[in.Name]) >= 64 {
			return "", errors.New("本次父任务内的消息接收者或内容无效")
		}
		if err := t.record(apigen.WorkspaceEvent{Thread: caller, Target: in.Name, Parent: "main", Kind: "message", Summary: "发送消息", Detail: publicText(in.Message, 8000)}); err != nil {
			return "", err
		}
		t.mail[in.Name] = append(t.mail[in.Name], caller+": "+in.Message)
		return "Message queued for " + in.Name, nil
	}
	if caller != "main" {
		return "", errors.New("仅主 Agent 可以委派和审查")
	}
	if op == "cloudlet_revise" {
		if !t.retained[in.Commit] || !commitPattern.MatchString(in.Commit) {
			return "", errors.New("该提交不属于本任务的已交付子任务")
		}
		in.Mode = "worktree"
		return t.delegate(ctx, in)
	}
	if op == "cloudlet_delegate" {
		in.Commit = ""
		return t.delegate(ctx, in)
	}
	child := t.children[in.Name]
	if child == nil {
		return "", errors.New("子任务不属于当前父任务")
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-child.done:
	}
	if child.err != nil {
		return "", child.err
	}
	switch op {
	case "cloudlet_result":
		if child.commit == "" {
			return child.answer, nil
		}
		delta, err := git(ctx, child.dir, "diff", "--no-ext-diff", "--no-textconv", child.base, child.commit)
		if err != nil {
			return "", err
		}
		if len(delta) > 128<<10 {
			return "", errors.New("子任务差异超过审查上限")
		}
		current, err := git(ctx, t.programs.directory, "rev-parse", "HEAD^{commit}")
		if err != nil {
			return "", err
		}
		child.reviewHead = current
		return child.answer + "\ncommit " + child.commit + "\nparent HEAD " + current + "\n" + delta, nil
	case "cloudlet_review":
		if child.reviewHead == "" || child.reviewed || in.Commit == "" || in.Commit != child.commit || strings.TrimSpace(in.Review) == "" {
			return "", errors.New("审查需要尚未处理的准确子提交和审查意见")
		}
		if err := t.record(apigen.WorkspaceEvent{Kind: "review", Thread: "main", Target: child.name, Summary: "审查 " + child.commit[:10], Detail: publicText(in.Review, 8000)}); err != nil {
			return "", err
		}
		if !in.Approve {
			child.reviewed = true
			return "Review rejected. Child commit retained.", nil
		}
		head, err := t.merge(ctx, child)
		if err != nil {
			if errors.Is(err, errMergeDecision) {
				t.decision = publicText(child.name+" · "+child.commit+" · "+err.Error(), 3800)
				return "Merge stopped. Return status decision and ask the user: " + err.Error(), nil
			}
			return "", err
		}
		child.reviewed = true
		return "Merged " + head, t.record(apigen.WorkspaceEvent{Kind: "merge", Thread: "main", Target: child.name, Summary: "合并已审查的提交", Detail: head})
	default:
		return "", fmt.Errorf("不支持的本机工具 %q", op)
	}
}
func overlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}
func validWritePath(path string) bool {
	return fs.ValidPath(path) && !strings.HasPrefix(path, ".") && !strings.Contains(path, "/.") && !strings.ContainsAny(path, "\\:*?[]")
}

func (t *localTeam) delegate(ctx context.Context, in teamInput) (string, error) {
	if !agentNamePattern.MatchString(in.Name) || in.Name == "main" || len(in.Task) > 12000 || strings.TrimSpace(in.Task) == "" || len(in.Files) == 0 || len(in.Files) > 32 || in.Mode != "worktree" && in.Mode != "shared" {
		return "", errors.New("请检查子任务名称、模式、内容和写入范围")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.children) >= 8 || t.children[in.Name] != nil {
		return "", errors.New("子任务名称重复或超过本次上限")
	}
	for _, path := range in.Files {
		if !validWritePath(path) {
			return "", fmt.Errorf("写入路径无效: %s", path)
		}
		for _, peer := range t.children {
			if peer.mode != "shared" || in.Mode != "shared" {
				continue
			}
			select {
			case <-peer.done:
				continue
			default:
			}
			for _, reserved := range peer.files {
				if overlap(reserved, path) {
					return "Busy: wait for " + peer.name + " before editing " + path, nil
				}
			}
		}
	}
	d := &localChild{name: in.Name, mode: in.Mode, files: in.Files, dir: t.programs.directory, done: make(chan struct{})}
	if in.Mode == "worktree" {
		base, err := git(ctx, d.dir, "rev-parse", "HEAD^{commit}")
		if err != nil {
			return "", err
		}
		d.base = base
		d.start = base
		if in.Commit != "" {
			refs, err := git(ctx, d.dir, "for-each-ref", "--points-at", in.Commit, "--format=%(refname)", "refs/heads/cloudlet/child/")
			if err != nil {
				return "", err
			}
			if refs == "" {
				return "", errors.New("原子任务的 HEAD 已经改变")
			}
			if _, err := git(ctx, d.dir, "merge-base", "--is-ancestor", base, in.Commit); err != nil {
				return "", fmt.Errorf("子任务基准已变化: %w", err)
			}
			d.start = in.Commit
		}
		uid := uuid.NewString()
		d.branch = "cloudlet/child/" + uid
		d.dir = filepath.Join(filepath.Dir(d.dir), "child-"+uid)
		if _, err := git(ctx, t.programs.directory, "worktree", "add", "--no-track", "-b", d.branch, d.dir, d.start); err != nil {
			return "", err
		}
	}
	if err := t.record(apigen.WorkspaceEvent{Thread: "main", Target: in.Name, Kind: "started", Summary: "委派子任务 · " + in.Mode, Detail: publicText(in.Task, 12000)}); err != nil {
		return "", err
	}
	t.children[in.Name] = d
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		defer close(d.done)
		d.err = t.child(d, in.Task)
		if d.err != nil {
			d.err = errors.Join(d.err, t.record(apigen.WorkspaceEvent{Thread: d.name, Parent: "main", Kind: "failed", Summary: "子任务执行中止"}))
		}
	}()
	return "Started " + d.name, nil
}

func (t *localTeam) child(child *localChild, prompt string) error {
	p := t.programs
	p.directory = child.dir
	data, err := json.Marshal(object{"task": prompt, "files": child.files, "mode": child.mode})
	if err != nil {
		return err
	}
	res, err := p.appTurn(t.ctx, data, child.name, t)
	if err != nil {
		return err
	}
	if res.Status != "done" {
		return fmt.Errorf("子任务 %s 未完成: %s", child.name, res.Summary)
	}
	child.answer = res.Summary + "\n" + res.Detail
	if child.mode == "worktree" {
		if p.sandbox != "workspace-write" {
			return errors.New("当前沙箱只允许读取")
		}
		if err := t.renew(); err != nil {
			return err
		}
		if err := checkChildBase(t.ctx, child); err != nil {
			return err
		}
		if _, err := git(t.ctx, p.directory, append([]string{"--literal-pathspecs", "add", "--all", "--"}, child.files...)...); err != nil {
			return err
		}
		staged, err := git(t.ctx, p.directory, "diff", "--cached", "--name-only")
		if err != nil {
			return err
		}
		if child.start != child.base {
			child.commit = child.start
		}
		if staged != "" {
			if _, err := git(t.ctx, p.directory, "commit", "-m", "feat: complete "+child.name); err != nil {
				return err
			}
			child.commit, err = git(t.ctx, p.directory, "rev-parse", "HEAD^{commit}")
			if err != nil {
				return err
			}
		}
		if err := cleanTree(t.ctx, p.directory); err != nil {
			return err
		}
	}
	return t.record(apigen.WorkspaceEvent{Thread: child.name, Parent: "main", Kind: "completed", Summary: publicText(res.Summary, 420), Detail: child.commit})
}

var errMergeDecision = errors.New("请在看板确认合并")

func cleanTree(ctx context.Context, dir string) error {
	status, err := git(ctx, dir, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return err
	}
	if status != "" {
		return fmt.Errorf("%w: 目录内有未提交的修改", errMergeDecision)
	}
	return nil
}
func checkChildBase(ctx context.Context, d *localChild) error {
	ref, err := git(ctx, d.dir, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return err
	}
	head, err := git(ctx, d.dir, "rev-parse", "HEAD^{commit}")
	if err != nil {
		return err
	}
	if head != d.start || ref != d.branch {
		return errors.New("子任务分支或起始提交已经变化")
	}
	if _, err := git(ctx, d.dir, "diff", "--cached", "--quiet"); err != nil {
		return fmt.Errorf("子任务不能自行暂存更改: %w", err)
	}
	return nil
}
func (t *localTeam) merge(ctx context.Context, child *localChild) (string, error) {
	dir := t.programs.directory
	if err := checkTaskBranch(ctx, dir, t.task.Id); err != nil {
		return "", err
	}
	if err := cleanTree(ctx, dir); err != nil {
		return "", err
	}
	head, err := git(ctx, dir, "rev-parse", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	branch := child.branch + "^{commit}"
	source, err := git(ctx, dir, "rev-parse", "--verify", branch)
	if err != nil {
		return "", err
	}
	if source != child.commit || head != child.reviewHead {
		return "", fmt.Errorf("%w: 审查后分支已变化", errMergeDecision)
	}
	if err := t.renew(); err != nil {
		return "", err
	}
	if _, err := git(ctx, dir, "merge-base", "--is-ancestor", child.base, head); err != nil {
		return "", errors.Join(errMergeDecision, err)
	}
	temp, err := os.MkdirTemp(filepath.Dir(dir), "integration-")
	if err != nil {
		return "", err
	}
	if _, err := git(ctx, dir, "worktree", "add", "--detach", temp, head); err != nil {
		return "", err
	}
	if _, err := git(ctx, temp, "merge", "--no-ff", "-m", "feat: integrate "+child.name, source); err != nil {
		return "", errors.Join(errMergeDecision, err)
	}
	check := t.programs
	check.directory = temp
	proof, _, err := check.verifyResult(ctx)
	if err != nil {
		return "", err
	}
	if *proof.ExitCode != 0 {
		return "", fmt.Errorf("%w: 合并验收退出码 %d", errMergeDecision, *proof.ExitCode)
	}
	if err := cleanTree(ctx, temp); err != nil {
		return "", err
	}
	merged, err := git(ctx, temp, "rev-parse", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	if err := t.renew(); err != nil {
		return "", err
	}
	if err := checkTaskBranch(ctx, dir, t.task.Id); err != nil {
		return "", err
	}
	if err := cleanTree(ctx, dir); err != nil {
		return "", err
	}
	for ref, want := range map[string]string{"HEAD": head, branch: source} {
		actual, err := git(ctx, dir, "rev-parse", "--verify", ref)
		if err != nil {
			return "", err
		}
		if actual != want {
			return "", fmt.Errorf("%w: 验证期间提交已更新", errMergeDecision)
		}
	}
	if _, err := git(ctx, dir, "merge", "--ff-only", merged); err != nil {
		return "", err
	}
	if _, err := git(ctx, dir, "worktree", "remove", temp); err != nil {
		return "", err
	}
	return merged, nil
}
