package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/pkg/client"
)

func newPlansCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var api *client.Client
	root := &cobra.Command{
		Use: "plans", Short: "Dispatch and supervise groups of dependent or independent tasks", Args: cobra.NoArgs,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if *output != "table" && *output != "json" {
				return fmt.Errorf("unsupported output format %q (choose table or json)", *output)
			}
			var err error
			api, err = projectClient(*endpoint, *cookie)
			return err
		},
	}
	create := &cobra.Command{
		Use: "create FILE", Short: "Dispatch a JSON plan (use - for stdin)", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			input := cmd.InOrStdin()
			if args[0] != "-" {
				file, err := os.Open(args[0])
				if err != nil {
					return fmt.Errorf("open plan: %w", err)
				}
				defer file.Close()
				input = file
			}
			var body apigen.CreateWorkPlanRequest
			decoder := json.NewDecoder(input)
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&body); err != nil {
				return fmt.Errorf("decode plan %s: %w", args[0], err)
			}
			if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
				if err != nil {
					return fmt.Errorf("read end of plan %s: %w", args[0], err)
				}
				return errors.New("provide one JSON plan")
			}
			result, err := api.CreateWorkPlan(cmd.Context(), *project, body)
			if err != nil {
				return err
			}
			return writePlan(cmd.OutOrStdout(), result, *output)
		},
	}
	var before string
	var limit int
	list := &cobra.Command{
		Use: "list", Short: "List task groups and their progress", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cursor, err := optionalUUID(before, "plan cursor")
			if err != nil {
				return err
			}
			page, err := api.ListWorkPlans(cmd.Context(), *project, &apigen.ListWorkPlansParams{Before: cursor, Limit: &limit})
			if err != nil {
				return err
			}
			if *output == "json" {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(page)
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			if _, err := fmt.Fprintln(w, "ID\tSTATE\tDONE\tRUNNING\tVERSION\tTITLE"); err != nil {
				return err
			}
			for _, p := range page.Plans {
				if _, err := fmt.Fprintf(w, "%s\t%s\t%d/%d\t%d/%d\t%d\t%s\n", p.Id, p.State, p.DoneCount, p.TaskCount, p.RunningCount, p.MaxParallel, p.Version, p.Title); err != nil {
					return err
				}
			}
			if page.NextBefore != nil {
				if _, err := fmt.Fprintln(w, "Next --before", page.NextBefore); err != nil {
					return err
				}
			}
			return w.Flush()
		},
	}
	list.Flags().StringVar(&before, "before", "", "continue at the previous page's next_before")
	list.Flags().IntVar(&limit, "limit", 50, "maximum number of plans (1 to 100)")
	get := &cobra.Command{
		Use: "get PLAN_ID", Short: "Inspect dependencies, assigned executors and attempts", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			detail, err := api.GetWorkPlan(cmd.Context(), *project, args[0])
			if err != nil {
				return err
			}
			return writePlan(cmd.OutOrStdout(), detail, *output)
		},
	}
	var state string
	var version, parallel int
	update := &cobra.Command{
		Use: "update PLAN_ID", Short: "Pause, stop, resume or resize a task group", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body := apigen.UpdateWorkPlanRequest{ExpectedVersion: version}
			if cmd.Flags().Changed("state") {
				value := apigen.WorkPlanState(state)
				if !value.Valid() {
					return fmt.Errorf("invalid plan state %q", state)
				}
				body.State = &value
			}
			if cmd.Flags().Changed("max-parallel") {
				body.MaxParallel = &parallel
			}
			detail, err := api.UpdateWorkPlan(cmd.Context(), *project, args[0], body)
			if err != nil {
				return err
			}
			return writePlan(cmd.OutOrStdout(), detail, *output)
		},
	}
	update.Flags().IntVar(&version, "expected-version", 0, "plan settings version just read")
	update.Flags().StringVar(&state, "state", "", "running, paused or stopped")
	update.Flags().IntVar(&parallel, "max-parallel", 0, "number of concurrent executions (1 to 32)")
	update.MarkFlagsOneRequired("state", "max-parallel")
	if err := update.MarkFlagRequired("expected-version"); err != nil {
		panic(err)
	}
	root.AddCommand(create, list, get, update)
	return root
}

func writePlan(out io.Writer, detail apigen.WorkPlanDetail, format string) error {
	if format == "json" {
		return json.NewEncoder(out).Encode(detail)
	}
	p := detail.Plan
	if _, err := fmt.Fprintf(out, "%s  %s  %s  version %d  done %d/%d  running %d/%d\n", p.Id, p.Title, p.State, p.Version, p.DoneCount, p.TaskCount, p.RunningCount, p.MaxParallel); err != nil {
		return err
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(w, "KEY\tTASK\tSTATUS\tEXECUTOR\tRUN\tDEPENDS ON\tTITLE"); err != nil {
		return err
	}
	for _, n := range detail.Nodes {
		var deps []string
		for _, d := range n.Blockers {
			deps = append(deps, fmt.Sprintf("#%d", d.Number))
		}
		agent, state := n.Agent, ""
		if n.Run != nil {
			state = string(n.Run.State)
			if n.Run.State != "queued" {
				agent = n.Run.Agent
			}
		}
		if agent == "" {
			agent = strings.Join(p.Agents, ",")
		}
		if _, err := fmt.Fprintf(w, "%s\t#%d\t%s\t%s\t%s\t%s\t%s\n", n.Key, n.Task.Number, n.Task.Status, agent, state, strings.Join(deps, ","), n.Task.Title); err != nil {
			return err
		}
	}
	return w.Flush()
}
