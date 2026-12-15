package main

import (
	"encoding/json"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func newInboxCommand() *cobra.Command {
	var endpoint, cookie, output string
	command := &cobra.Command{
		Use: "inbox", Short: "Show tasks, requests and goals that need the current account", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, err := projectClient(endpoint, cookie)
			if err != nil {
				return err
			}
			inbox, err := api.GetWorkInbox(cmd.Context())
			if err != nil {
				return err
			}
			if output == "json" {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(inbox)
			}
			if output != "table" {
				return fmt.Errorf("unsupported output format %q (choose table or json)", output)
			}
			return writeWorkInbox(cmd, inbox)
		},
	}
	command.Flags().StringVar(&endpoint, "endpoint", "http://127.0.0.1:8080", "management API endpoint")
	command.Flags().StringVar(&cookie, "cookie", os.Getenv("CLOUDLET_COOKIE"), "authenticated session Cookie header (or CLOUDLET_COOKIE)")
	command.Flags().StringVar(&output, "output", "table", "output format: table or json")
	return command
}

func writeWorkInbox(cmd *cobra.Command, inbox apigen.WorkInbox) error {
	out := cmd.OutOrStdout()
	if len(inbox.Tasks) > 0 {
		if _, err := fmt.Fprintln(out, "ASSIGNED TASKS"); err != nil {
			return err
		}
		writer := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		if _, err := fmt.Fprintln(writer, "PROJECT\tNUMBER\tSTATUS\tPRIORITY\tVERSION\tTITLE"); err != nil {
			return err
		}
		for _, task := range inbox.Tasks {
			if _, err := fmt.Fprintf(writer, "%s\t#%d\t%s\t%s\t%d\t%s\n", task.ProjectId, task.Number, task.Status, task.Priority, task.Version, task.Title); err != nil {
				return err
			}
		}
		if err := writer.Flush(); err != nil {
			return err
		}
	}
	if len(inbox.Requests) > 0 {
		if _, err := fmt.Fprintln(out, "\nOPEN REQUESTS"); err != nil {
			return err
		}
		writer := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		if _, err := fmt.Fprintln(writer, "REQUEST\tPROJECT\tTASK\tKIND\tFROM\tTITLE"); err != nil {
			return err
		}
		for _, item := range inbox.Requests {
			if _, err := fmt.Fprintf(writer, "%s\t%s\t#%d %s\t%s\t%s\t%s\n",
				item.Request.Id, item.ProjectName, item.TaskNumber, item.TaskTitle,
				item.Request.Kind, item.RequesterEmail, item.Request.Title); err != nil {
				return err
			}
		}
		if err := writer.Flush(); err != nil {
			return err
		}
	}
	if len(inbox.Goals) > 0 {
		if _, err := fmt.Fprintln(out, "\nACTIVE GOALS"); err != nil {
			return err
		}
		writer := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		if _, err := fmt.Fprintln(writer, "GOAL\tPROJECT\tSTATUS\tTASKS\tTITLE"); err != nil {
			return err
		}
		for _, goal := range inbox.Goals {
			if _, err := fmt.Fprintf(writer, "%s\t%s\t%s\t%d/%d\t%s\n",
				goal.Id, goal.ProjectId, goal.Status, goal.CompletedTaskCount, goal.TaskCount, goal.Title); err != nil {
				return err
			}
		}
		if err := writer.Flush(); err != nil {
			return err
		}
	}
	if inbox.UnreadUpdates > 0 {
		_, err := fmt.Fprintf(out, "关注任务有 %d 条未读更新\n", inbox.UnreadUpdates)
		return err
	}
	if len(inbox.Tasks) == 0 && len(inbox.Requests) == 0 && len(inbox.Goals) == 0 {
		_, err := fmt.Fprintln(out, "收件箱为空")
		return err
	}
	return nil
}
