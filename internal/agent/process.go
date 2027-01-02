// Package agent runs an explicitly configured local Codex and verifier.
// The operator selects the checkout, worktree root and verification command.
package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/apigen"
)

type Config struct {
	RunscImage   string
	ModelNetwork string
	Team         bool
	Magpie       bool
	ArchiveDir   string
	Readers      []string
	trial        *trialInput
	Preview      Preview
	PreviewTask  string
	ProjectID    string
	PlanID       *uuid.UUID
	AllPlans     bool
	Worktrees    string
	Parallel     int
	Agent        string
	Directory    string
	Sandbox      string
	Verify       []string
	Timeout      time.Duration
	Turns        int
	Poll         time.Duration
	Once         bool
}

// ValidatePlan checks local options before prompting for Cloudlet credentials.
func (cfg Config) ValidatePlan() error {
	if (cfg.RunscImage != "" || cfg.ModelNetwork != "") && (!cfg.Team || cfg.RunscImage == "" || cfg.ModelNetwork == "" || !cfg.Magpie) {
		return errors.New("runsc requires --team, --magpie, --runsc-image and --model-network")
	}
	if err := cfg.validateDelivery(); err != nil {
		return err
	}
	if cfg.Parallel < 0 || cfg.Parallel > 32 || cfg.Parallel > 1 && cfg.Worktrees == "" {
		return errors.New("parallel execution requires --worktrees and at most 32 workers")
	}
	if cfg.AllPlans && cfg.PlanID != nil {
		return errors.New("choose --plan or --all-plans")
	}
	if cfg.AllPlans && cfg.Worktrees == "" {
		return errors.New("--all-plans requires --worktrees")
	}
	if cfg.Worktrees != "" && (cfg.PlanID == nil && !cfg.AllPlans || cfg.trial != nil) {
		return errors.New("--worktrees requires --plan or --all-plans outside an evaluation")
	}
	if cfg.AllPlans && cfg.Preview.enabled() {
		return errors.New("publishing a preview requires --plan and --preview-task")
	}
	if cfg.PreviewTask != "" && (cfg.PlanID == nil || !cfg.Preview.enabled()) {
		return errors.New("--preview-task requires --plan, --preview-dir, --preview-site and --preview-contains")
	}
	if cfg.PlanID != nil && cfg.Preview.enabled() && cfg.PreviewTask == "" {
		return errors.New("select a single plan task to publish with --preview-task")
	}
	return nil
}

type programs struct {
	network   string
	container string
	magpie    bool
	taskKey   string
	codex     string
	verify    []string
	directory string
	sandbox   string
}

func resolve(cfg Config) (programs, error) {
	if cfg.Directory == "" || !filepath.IsAbs(cfg.Directory) {
		return programs{}, errors.New("workspace must be an absolute path")
	}
	dir, err := filepath.EvalSymlinks(cfg.Directory)
	if err != nil {
		return programs{}, fmt.Errorf("locate workspace: %w", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return programs{}, fmt.Errorf("read workspace: %w", err)
	}
	if !info.IsDir() || dir == "/" {
		return programs{}, errors.New("choose a dedicated project directory")
	}
	if cfg.Sandbox != "read-only" && cfg.Sandbox != "workspace-write" {
		return programs{}, errors.New("sandbox must be read-only or workspace-write")
	}
	if len(cfg.Verify) == 0 || strings.TrimSpace(cfg.Verify[0]) == "" {
		return programs{}, errors.New("provide an independent verification command after --")
	}
	verify := slices.Clone(cfg.Verify)
	program, err := exec.LookPath(verify[0])
	if err != nil {
		return programs{}, fmt.Errorf("locate verifier: %w", err)
	}
	if !filepath.IsAbs(program) {
		return programs{}, errors.New("use an absolute verifier path or a program on PATH")
	}
	if inWorkspace(dir, program) {
		return programs{}, errors.New("install the verifier outside the agent workspace")
	}
	verify[0] = program
	codex, err := exec.LookPath("codex")
	if err != nil {
		return programs{}, fmt.Errorf("locate Codex CLI: %w", err)
	}
	if !filepath.IsAbs(codex) || inWorkspace(dir, codex) {
		return programs{}, errors.New("install Codex outside the agent workspace")
	}
	return programs{container: cfg.RunscImage, network: cfg.ModelNetwork, magpie: cfg.Magpie, codex: codex, verify: verify, directory: dir, sandbox: cfg.Sandbox}, nil
}

func inWorkspace(dir, file string) bool {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return true
	}
	real, err := filepath.EvalSymlinks(file)
	if err != nil {
		return true
	}
	rel, err := filepath.Rel(root, real)
	return err != nil || filepath.IsLocal(rel)
}

func command(ctx context.Context, dir string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = []string{}
	// Keep the Cloudlet session, inherited deployment secrets and model tokens
	// out of the child processes. Codex authenticates using its local login.
	for _, key := range []string{"HOME", "PATH", "USER", "TMPDIR", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "CODEX_HOME", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 3 * time.Second
	return cmd
}

type excerpt struct{ buf bytes.Buffer }

func (w *excerpt) Write(p []byte) (int, error) {
	n := min(len(p), 8192-w.buf.Len())
	if n > 0 {
		if _, err := w.buf.Write(p[:n]); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (p programs) verifyResult(ctx context.Context) (apigen.WorkVerification, string, error) {
	var cmd *exec.Cmd
	if p.container != "" {
		var err error
		cmd, err = p.sandboxCommand(ctx, p.verify)
		if err != nil {
			return apigen.WorkVerification{}, "", err
		}
	} else {
		cmd = command(ctx, p.directory, p.verify)
	}
	if p.taskKey != "" {
		cmd.Env = append(cmd.Env, "CLOUDLET_TASK_KEY="+p.taskKey)
	}
	hash := sha256.New()
	var output excerpt
	stream := io.MultiWriter(hash, &output)
	cmd.Stdout = stream
	cmd.Stderr = stream
	err := cmd.Run()
	if ctx.Err() != nil {
		return apigen.WorkVerification{}, "", ctx.Err()
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return apigen.WorkVerification{}, "", fmt.Errorf("run verifier: %w", err)
		}
	}
	code := cmd.ProcessState.ExitCode()
	return apigen.WorkVerification{Name: filepath.Base(p.verify[0]), ExitCode: &code, Sha256: fmt.Sprintf("%x", hash.Sum(nil))}, strings.ToValidUTF8(output.buf.String(), ""), nil
}

// Read only public lifecycle fields. Command lines, tool output, assistant
// reasoning and model authentication details never enter task activities.
type codexEvent struct {
	Type string `json:"type"`
	Item struct {
		Type     string `json:"type"`
		ExitCode *int   `json:"exit_code"`
		Status   string `json:"status"`
	} `json:"item"`
	Usage struct {
		Input  int `json:"input_tokens"`
		Output int `json:"output_tokens"`
	} `json:"usage"`
}

func (event codexEvent) summary() string {
	switch event.Type {
	case "thread.started":
		return "已启动 Codex 会话"
	case "turn.completed":
		return fmt.Sprintf("本轮输入 %d 个 token，输出 %d 个 token", event.Usage.Input, event.Usage.Output)
	case "item.completed":
		switch event.Item.Type {
		case "command_execution":
			if event.Item.ExitCode != nil {
				return fmt.Sprintf("命令执行结束，退出码 %d", *event.Item.ExitCode)
			}
			return "命令执行结束"
		case "file_change":
			return "已处理文件变更"
		case "mcp_tool_call":
			return "MCP 工具调用结束"
		case "web_search":
			return "网页搜索结束"
		}
	}
	return ""
}

type result struct {
	Status   string   `json:"status"`
	Summary  string   `json:"summary"`
	Detail   string   `json:"detail"`
	NextStep string   `json:"next_step"`
	Options  []string `json:"options"`
}

const resultSchema = `{
 "type":"object",
 "properties":{
  "status":{"type":"string","enum":["done","continue","decision","failed"]},
  "summary":{"type":"string"},
  "detail":{"type":"string"},
  "next_step":{"type":"string"},
  "options":{"type":"array","items":{"type":"string"}}
 },
 "required":["status","summary","detail","next_step","options"],
 "additionalProperties":false
}`

func (p programs) turn(ctx context.Context, prompt []byte, report func(string) error) (out result, runErr error) {
	tmp, err := os.MkdirTemp("", "cloudlet-turn-*")
	if err != nil {
		return result{}, err
	}
	defer func() { runErr = errors.Join(runErr, os.RemoveAll(tmp)) }()
	schema := filepath.Join(tmp, "result.schema.json")
	final := filepath.Join(tmp, "result.json")
	if err := os.WriteFile(schema, []byte(resultSchema), 0600); err != nil {
		return result{}, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	args := []string{p.codex, "exec", "--ephemeral"}
	if !p.magpie {
		args = append(args, "--ignore-user-config")
	}
	cmd := command(ctx, p.directory, append(args, "--sandbox", p.sandbox, "--cd", p.directory, "--json", "--output-schema", schema, "--output-last-message", final, "-"))
	cmd.Stdin = bytes.NewReader(prompt)
	var diagnostic excerpt
	cmd.Stderr = &diagnostic
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return result{}, err
	}
	if err := cmd.Start(); err != nil {
		return result{}, fmt.Errorf("start Codex: %w", err)
	}
	decoder := json.NewDecoder(stdout)
	for {
		var event codexEvent
		err := decoder.Decode(&event)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			cancel()
			return result{}, errors.Join(fmt.Errorf("read Codex events: %w", err), cmd.Wait())
		}
		if summary := event.summary(); summary != "" {
			if err := report(summary); err != nil {
				cancel()
				return result{}, errors.Join(err, cmd.Wait())
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		return result{}, fmt.Errorf("Codex execution: %w (%s)", err, strings.TrimSpace(diagnostic.buf.String()))
	}
	data, err := os.ReadFile(final)
	if err != nil {
		return result{}, fmt.Errorf("read Codex result: %w", err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return result{}, fmt.Errorf("decode Codex result: %w", err)
	}
	if n := len([]rune(strings.TrimSpace(out.Summary))); n < 1 || n > 200 || len([]rune(out.Detail)) > 4000 || len([]rune(out.NextStep)) > 2000 {
		return result{}, errors.New("invalid Codex result lengths")
	}
	return out, nil
}
