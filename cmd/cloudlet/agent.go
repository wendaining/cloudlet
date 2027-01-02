package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/wendaining/cloudlet/internal/agent"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/pkg/client"
	"golang.org/x/term"
)

func newAgentCommand() *cobra.Command {
	var cfg agent.Config
	var endpoint, email, planID string
	var access bool
	root := &cobra.Command{Use: "agent", Short: "Run and inspect project work using a local Codex CLI", Args: cobra.NoArgs}
	root.PersistentFlags().BoolVar(&access, "cloudflare-access", false, "read the current HTTPS application token with cf access token")
	root.PersistentFlags().StringVar(&endpoint, "endpoint", "http://127.0.0.1:8080", "management API endpoint")
	root.PersistentFlags().StringVar(&cfg.ProjectID, "project", "", "project ID")
	root.PersistentFlags().StringVar(&email, "email", "", "prompt for a password instead of using CLOUDLET_COOKIE")
	root.PersistentFlags().StringVar(&cfg.Agent, "name", "codex", "local executor name")
	if err := root.MarkPersistentFlagRequired("project"); err != nil {
		panic(err)
	}
	connect := func(cmd *cobra.Command) (*client.Client, error) {
		api, err := client.New(endpoint)
		if err != nil {
			return nil, err
		}
		if err := api.CheckAgentEndpoint(); err != nil {
			return nil, err
		}
		if access {
			if !strings.HasPrefix(endpoint, "https://") {
				return nil, errors.New("Cloudflare Access 需要 HTTPS 入口")
			}
			output, err := exec.CommandContext(cmd.Context(), "cf", "access", "token", endpoint).Output()
			if err != nil {
				return nil, fmt.Errorf("请先使用 cf access login 登录当前应用: %w", err)
			}
			if err := api.SetAccessToken(strings.TrimSpace(string(output))); err != nil {
				return nil, err
			}
		}
		if email != "" {
			if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "Cloudlet password for %s at %s: ", email, endpoint); err != nil {
				return nil, err
			}
			password, err := term.ReadPassword(int(os.Stdin.Fd()))
			if err != nil {
				return nil, fmt.Errorf("read password: %w", err)
			}
			defer clear(password)
			if _, err := fmt.Fprintln(cmd.ErrOrStderr()); err != nil {
				return nil, err
			}
			if err := api.Login(cmd.Context(), email, string(password)); err != nil {
				return nil, err
			}
		} else {
			cookie := os.Getenv("CLOUDLET_COOKIE")
			if cookie == "" {
				return nil, errors.New("provide --email or set CLOUDLET_COOKIE")
			}
			if err := api.SetSessionCookie(cookie); err != nil {
				return nil, err
			}
		}
		return api, nil
	}
	watch := &cobra.Command{Use: "watch --workspace DIR -- COMMAND [ARG...]", Short: "Claim work, run Codex and independently check the result",
		Args: func(cmd *cobra.Command, args []string) error {
			if cmd.ArgsLenAtDash() != 0 || len(args) == 0 {
				return errors.New("provide a local verification command after --")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if cfg.Preview.Host != "" && !cmd.Flags().Changed("preview-site") {
				return errors.New("--preview-host requires --preview-dir, --preview-site and --preview-contains")
			}
			if cmd.Flags().Changed("preview-site") && cfg.Preview.Site == "" {
				return errors.New("--preview-site requires a site name")
			}
			if _, err := cfg.Preview.Resolve(); err != nil {
				return err
			}
			plan, err := optionalUUID(planID, "plan ID")
			if err != nil {
				return err
			}
			cfg.PlanID = plan
			if cfg.Parallel < 1 || cfg.Parallel > 32 {
				return errors.New("--parallel must be between 1 and 32")
			}
			if err := cfg.ValidatePlan(); err != nil {
				return err
			}
			api, err := connect(cmd)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			cfg.Verify = args
			return agent.Watch(ctx, api, cfg, cmd.OutOrStdout())
		}}
	watch.Flags().StringVar(&cfg.RunscImage, "runsc-image", "", "immutable local image ID for the workspace and verifier")
	watch.Flags().StringVar(&cfg.ModelNetwork, "model-network", "", "private workspace network with only the model gateway")
	watch.Flags().BoolVar(&cfg.Magpie, "magpie", false, "use the local Magpie-configured Codex provider")
	watch.Flags().BoolVar(&cfg.Team, "team", false, "enable local collaboration and record subagent activity")
	watch.Flags().StringVar(&cfg.ArchiveDir, "archive-dir", "", "explicit tracked source directory to archive by commit")
	watch.Flags().StringSliceVar(&cfg.Readers, "workspace-reader", nil, "project member UUID allowed to read archived files and collaboration details")
	watch.Flags().StringVar(&cfg.Directory, "workspace", "", "absolute path to a trusted Git checkout")
	watch.Flags().StringVar(&planID, "plan", "", "only claim tasks from this plan ID")
	watch.Flags().BoolVar(&cfg.AllPlans, "all-plans", false, "watch current and future plans for this account, project and executor")
	watch.Flags().StringVar(&cfg.Worktrees, "worktrees", "", "absolute directory for isolated Git worktrees, local commits and prerequisite merges")
	watch.Flags().IntVar(&cfg.Parallel, "parallel", 1, "number of concurrent local workers across the selected plans (1 to 32)")
	watch.Flags().StringVar(&cfg.Sandbox, "sandbox", "read-only", "Codex permissions: read-only or workspace-write")
	watch.Flags().DurationVar(&cfg.Timeout, "timeout", 30*time.Minute, "total execution budget per claim")
	watch.Flags().DurationVar(&cfg.Poll, "poll", 3*time.Second, "waiting time between empty claims")
	watch.Flags().IntVar(&cfg.Turns, "turns", 3, "maximum Codex turns per claim (1 to 20)")
	watch.Flags().BoolVar(&cfg.Once, "once", false, "check the queue once per worker and exit")
	watch.Flags().StringVar(&cfg.Preview.Directory, "preview-dir", "", "publish only index.html from this directory inside the workspace")
	watch.Flags().StringVar(&cfg.Preview.Site, "preview-site", "", "dedicated preview site name")
	watch.Flags().Func("preview-task", "publish only this task key in the selected plan", func(key string) error {
		if key == "" || cfg.PreviewTask != "" {
			return errors.New("provide exactly one nonempty --preview-task")
		}
		cfg.PreviewTask = key
		return nil
	})
	watch.Flags().Func("preview-host", "publish at a single `NAME.localhost` (defaults to SITE.localhost)", func(host string) error {
		if host == "" || cfg.Preview.Host != "" {
			return errors.New("provide exactly one nonempty --preview-host")
		}
		cfg.Preview.Host = host
		return nil
	})
	watch.Flags().StringVar(&cfg.Preview.Contains, "preview-contains", "", "required preview page text")
	watch.MarkFlagsRequiredTogether("preview-dir", "preview-site", "preview-contains")
	if err := watch.MarkFlagRequired("workspace"); err != nil {
		panic(err)
	}
	var version, retries int
	queue := &cobra.Command{Use: "queue TASK_ID", Short: "Queue a task for this executor", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		api, err := connect(cmd)
		if err != nil {
			return err
		}
		run, err := api.QueueWorkRun(cmd.Context(), cfg.ProjectID, args[0], apigen.QueueWorkRunRequest{Agent: cfg.Agent, ExpectedVersion: version, Retries: &retries})
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(run)
	}}
	queue.Flags().IntVar(&version, "expected-version", 0, "task version just read")
	queue.Flags().IntVar(&retries, "retries", 1, "recoveries allowed after the executor goes offline (0 to 5)")
	if err := queue.MarkFlagRequired("expected-version"); err != nil {
		panic(err)
	}
	var activeOnly bool
	var requestedBy, before string
	var limit int
	list := &cobra.Command{Use: "list [TASK_ID]", Short: "Read execution history", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		requester, err := optionalUUID(requestedBy, "requester")
		if err != nil {
			return err
		}
		cursor, err := optionalUUID(before, "cursor")
		if err != nil {
			return err
		}
		if limit < 1 || limit > 100 {
			return errors.New("limit must be between 1 and 100")
		}
		params := &apigen.ListWorkRunsParams{ActiveOnly: &activeOnly, RequestedBy: requester, Before: cursor, Limit: &limit}
		if len(args) > 0 {
			value, err := optionalUUID(args[0], "task")
			if err != nil {
				return err
			}
			params.TaskId = value
		}
		api, err := connect(cmd)
		if err != nil {
			return err
		}
		runs, err := api.ListWorkRuns(cmd.Context(), cfg.ProjectID, params)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(runs)
	}}
	list.Flags().BoolVar(&activeOnly, "active", false, "show only queued and running attempts")
	list.Flags().StringVar(&requestedBy, "requested-by", "", "filter by the dispatching account ID")
	list.Flags().StringVar(&before, "before", "", "continue at the next_before cursor")
	list.Flags().IntVar(&limit, "limit", 50, "maximum number of attempts (1 to 100)")
	cancel := &cobra.Command{Use: "cancel RUN_ID REASON", Short: "Stop an agent attempt", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		api, err := connect(cmd)
		if err != nil {
			return err
		}
		run, err := api.CancelWorkRun(cmd.Context(), cfg.ProjectID, args[0], apigen.CancelWorkRunRequest{Reason: args[1]})
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(run)
	}}
	evaluate := &cobra.Command{Use: "evaluate CASE_ID", Short: "Compare two Codex runs in separate temporary checkouts using the same source page", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		api, err := connect(cmd)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		result, err := agent.Evaluate(ctx, api, cfg.ProjectID, args[0], cmd.ErrOrStderr())
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}}
	status := &cobra.Command{Use: "status", Short: "Show the latest executor contacts and queue sizes for this account", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		api, err := connect(cmd)
		if err != nil {
			return err
		}
		reply, err := api.ListWorkExecutors(cmd.Context(), cfg.ProjectID)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(reply)
	}}
	root.AddCommand(watch, queue, list, cancel, evaluate, status)
	return root
}
