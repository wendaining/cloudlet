package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func newTasksCommand() *cobra.Command {
	var endpoint, cookie, output, project string
	tasks := &cobra.Command{Use: "tasks", Short: "Create, inspect and advance project work", Args: cobra.NoArgs}
	tasks.PersistentFlags().StringVar(&endpoint, "endpoint", "http://127.0.0.1:8080", "management API endpoint")
	tasks.PersistentFlags().StringVar(&cookie, "cookie", os.Getenv("CLOUDLET_COOKIE"), "authenticated session Cookie header (or CLOUDLET_COOKIE)")
	tasks.PersistentFlags().StringVar(&output, "output", "table", "output format: table or json")
	tasks.PersistentFlags().StringVar(&project, "project", "", "project ID")
	_ = tasks.MarkPersistentFlagRequired("project")

	tasks.AddCommand(
		newPlansCommand(&endpoint, &cookie, &output, &project),
		newTaskKnowledgeCommand(&endpoint, &cookie, &project),
		newTaskResourcesCommand(&endpoint, &cookie, &project),
		newSiteCheckCommand(&endpoint, &cookie, &project),
		newTasksListCommand(&endpoint, &cookie, &output, &project),
		newTasksGetCommand(&endpoint, &cookie, &output, &project),
		newTasksCreateCommand(&endpoint, &cookie, &output, &project),
		newTasksUpdateCommand(&endpoint, &cookie, &output, &project),
		newTasksTransitionCommand(&endpoint, &cookie, &output, &project),
		newTasksLogCommand(&endpoint, &cookie, &output, &project),
		newTasksChecklistCommand(&endpoint, &cookie, &output, &project),
		newTasksDependencyCommand(&endpoint, &cookie, &output, &project),
		newTasksAskCommand(&endpoint, &cookie, &output, &project),
		newTasksAnswerCommand(&endpoint, &cookie, &output, &project),
		newTasksWithdrawCommand(&endpoint, &cookie, &output, &project),
	)
	return tasks
}

func newSiteCheckCommand(endpoint, cookie, project *string) *cobra.Command {
	var input apigen.CheckWorkSiteRequest
	check := &cobra.Command{Use: "check-site <task-id>", Short: "Verify the published home page and save its version and response digest", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			check, err := api.CheckWorkSite(cmd.Context(), *project, args[0], input)
			if err != nil {
				return err
			}
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(check); err != nil {
				return err
			}
			if !check.Passed {
				return fmt.Errorf("site %s did not meet its acceptance criteria (HTTP %d)", check.SiteName, check.StatusCode)
			}
			return nil
		},
	}
	check.Flags().StringVar(&input.SiteName, "site", "", "published site name")
	check.Flags().StringVar(&input.ExpectedText, "contains", "", "expected home page text")
	check.Flags().IntVar(&input.ExpectedVersion, "expected-version", 0, "task version read by the caller")
	for _, name := range []string{"site", "contains", "expected-version"} {
		if err := check.MarkFlagRequired(name); err != nil {
			panic(err)
		}
	}
	return check
}

func newTasksListCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var status, priority, owner, tag, query string
	var mine, unassigned, trial, planCandidate bool
	var before int64
	var limit int
	command := &cobra.Command{
		Use: "list", Short: "List project tasks", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			params := &apigen.ListWorkTasksParams{
				PlanCandidate: optionalBool(planCandidate),
				Tag:           optionalString(tag), Q: optionalString(query), Mine: optionalBool(mine),
				Unassigned: optionalBool(unassigned), Limit: optionalInt(limit),
			}
			if cmd.Flags().Changed("trial") {
				params.Trial = &trial
			}
			if status != "" {
				value := apigen.WorkTaskStatus(status)
				if !value.Valid() {
					return fmt.Errorf("invalid task status %q", status)
				}
				params.Status = &value
			}
			if priority != "" {
				value := apigen.WorkTaskPriority(priority)
				if !value.Valid() {
					return fmt.Errorf("invalid priority %q", priority)
				}
				params.Priority = &value
			}
			if owner != "" {
				value, err := uuid.Parse(owner)
				if err != nil {
					return fmt.Errorf("invalid owner ID: %w", err)
				}
				params.OwnerId = &value
			}
			if before > 0 {
				params.Before = &before
			}
			page, err := api.ListWorkTasks(cmd.Context(), *project, params)
			if err != nil {
				return err
			}
			return writeWorkTaskPage(cmd.OutOrStdout(), page, *output)
		},
	}
	command.Flags().StringVar(&status, "status", "", "task status")
	command.Flags().StringVar(&priority, "priority", "", "priority: high, normal or low")
	command.Flags().StringVar(&owner, "owner", "", "owner user ID")
	command.Flags().BoolVar(&mine, "mine", false, "only tasks assigned to the current account")
	command.Flags().BoolVar(&trial, "trial", false, "show only evaluation trials (use --trial=false for ordinary tasks)")
	command.Flags().BoolVar(&unassigned, "unassigned", false, "only unassigned tasks")
	command.Flags().BoolVar(&planCandidate, "plan-candidate", false, "only tasks eligible for a new plan")
	command.Flags().StringVar(&tag, "tag", "", "required tag")
	command.Flags().StringVar(&query, "query", "", "search title, description, next step and outcome")
	command.Flags().Int64Var(&before, "before", 0, "read tasks numbered below this value")
	command.Flags().IntVar(&limit, "limit", 50, "page size from 1 to 100")
	return command
}

func newTasksGetCommand(endpoint, cookie, output, project *string) *cobra.Command {
	return &cobra.Command{
		Use: "get <task-id>", Short: "Show a task with its checklist, dependencies, requests and activity", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			detail, err := api.GetWorkTask(cmd.Context(), *project, args[0])
			if err != nil {
				return err
			}
			return writeWorkTaskDetail(cmd.OutOrStdout(), detail, *output)
		},
	}
}

func newTasksCreateCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var title, description, nextStep, priority, owner, reviewer, due, eta string
	var tags []string
	command := &cobra.Command{
		Use: "create", Short: "Create a task", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			body := apigen.CreateWorkTaskRequest{
				Title: title, Description: optionalString(description), NextStep: optionalString(nextStep),
			}
			if priority != "" {
				value := apigen.WorkTaskPriority(priority)
				if !value.Valid() {
					return fmt.Errorf("invalid priority %q", priority)
				}
				body.Priority = &value
			}
			if body.OwnerId, err = optionalUUID(owner, "owner"); err != nil {
				return err
			}
			if body.ReviewerId, err = optionalUUID(reviewer, "reviewer"); err != nil {
				return err
			}
			if body.DueAt, err = optionalTime(due, "due"); err != nil {
				return err
			}
			if body.EtaAt, err = optionalTime(eta, "eta"); err != nil {
				return err
			}
			if len(tags) > 0 {
				body.Tags = &tags
			}
			task, err := api.CreateWorkTask(cmd.Context(), *project, body)
			if err != nil {
				return err
			}
			return writeWorkTask(cmd.OutOrStdout(), task, *output)
		},
	}
	command.Flags().StringVar(&title, "title", "", "task title")
	command.Flags().StringVar(&description, "description", "", "task description")
	command.Flags().StringVar(&nextStep, "next-step", "", "current next step")
	command.Flags().StringVar(&priority, "priority", "normal", "priority: high, normal or low")
	command.Flags().StringVar(&owner, "owner", "", "owner user ID")
	command.Flags().StringVar(&reviewer, "reviewer", "", "reviewer user ID")
	command.Flags().StringVar(&due, "due", "", "due time in RFC3339 format")
	command.Flags().StringVar(&eta, "eta", "", "estimated completion time in RFC3339 format")
	command.Flags().StringSliceVar(&tags, "tag", nil, "task tag, repeatable")
	_ = command.MarkFlagRequired("title")
	return command
}

func newTasksUpdateCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var expectedVersion int
	var title, description, nextStep, priority, owner, reviewer, due, eta string
	var clearOwner, clearReviewer, clearDue, clearEta bool
	var tags []string
	command := &cobra.Command{
		Use: "update <task-id>", Short: "Update task fields without changing status", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			body := apigen.UpdateWorkTaskRequest{
				ExpectedVersion: expectedVersion, ClearOwner: optionalBool(clearOwner),
				ClearReviewer: optionalBool(clearReviewer), ClearDueAt: optionalBool(clearDue),
				ClearEtaAt: optionalBool(clearEta),
			}
			changed := false
			if cmd.Flags().Changed("title") {
				body.Title = &title
				changed = true
			}
			if cmd.Flags().Changed("description") {
				body.Description = &description
				changed = true
			}
			if cmd.Flags().Changed("next-step") {
				body.NextStep = &nextStep
				changed = true
			}
			if cmd.Flags().Changed("priority") {
				value := apigen.WorkTaskPriority(priority)
				if !value.Valid() {
					return fmt.Errorf("invalid priority %q", priority)
				}
				body.Priority = &value
				changed = true
			}
			if cmd.Flags().Changed("owner") {
				if body.OwnerId, err = optionalUUID(owner, "owner"); err != nil {
					return err
				}
				changed = true
			}
			if cmd.Flags().Changed("reviewer") {
				if body.ReviewerId, err = optionalUUID(reviewer, "reviewer"); err != nil {
					return err
				}
				changed = true
			}
			if cmd.Flags().Changed("due") {
				if body.DueAt, err = optionalTime(due, "due"); err != nil {
					return err
				}
				changed = true
			}
			if cmd.Flags().Changed("eta") {
				if body.EtaAt, err = optionalTime(eta, "eta"); err != nil {
					return err
				}
				changed = true
			}
			if cmd.Flags().Changed("tag") {
				body.Tags = &tags
				changed = true
			}
			if clearOwner || clearReviewer || clearDue || clearEta {
				changed = true
			}
			if !changed {
				return fmt.Errorf("provide at least one task field to update")
			}
			task, err := api.UpdateWorkTask(cmd.Context(), *project, args[0], body)
			if err != nil {
				return err
			}
			return writeWorkTask(cmd.OutOrStdout(), task, *output)
		},
	}
	command.Flags().IntVar(&expectedVersion, "expected-version", 0, "task version read by the caller")
	command.Flags().StringVar(&title, "title", "", "task title")
	command.Flags().StringVar(&description, "description", "", "task description")
	command.Flags().StringVar(&nextStep, "next-step", "", "current next step")
	command.Flags().StringVar(&priority, "priority", "", "priority: high, normal or low")
	command.Flags().StringVar(&owner, "owner", "", "owner user ID")
	command.Flags().BoolVar(&clearOwner, "clear-owner", false, "remove the owner")
	command.Flags().StringVar(&reviewer, "reviewer", "", "reviewer user ID")
	command.Flags().BoolVar(&clearReviewer, "clear-reviewer", false, "remove the reviewer")
	command.Flags().StringVar(&due, "due", "", "due time in RFC3339 format")
	command.Flags().BoolVar(&clearDue, "clear-due", false, "remove the due time")
	command.Flags().StringVar(&eta, "eta", "", "estimated completion time in RFC3339 format")
	command.Flags().BoolVar(&clearEta, "clear-eta", false, "remove the estimated completion time")
	command.Flags().StringSliceVar(&tags, "tag", nil, "replace tags")
	_ = command.MarkFlagRequired("expected-version")
	return command
}

func newTasksTransitionCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var action, note, nextStep, waitingReason, outcome, closedReason, parkedUntil, reviewer string
	var expectedVersion int
	command := &cobra.Command{
		Use: "transition <task-id>", Short: "Start, wait, resume, review, complete, park, close or reopen a task", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			value := apigen.WorkTaskAction(action)
			if !value.Valid() {
				return fmt.Errorf("invalid task action %q", action)
			}
			body := apigen.TransitionWorkTaskRequest{
				Action: value, ExpectedVersion: expectedVersion, Note: optionalString(note),
				NextStep: optionalString(nextStep), WaitingReason: optionalString(waitingReason),
				Outcome: optionalString(outcome), ClosedReason: optionalString(closedReason),
			}
			if body.ParkedUntil, err = optionalTime(parkedUntil, "parked-until"); err != nil {
				return err
			}
			if body.ReviewerId, err = optionalUUID(reviewer, "reviewer"); err != nil {
				return err
			}
			task, err := api.TransitionWorkTask(cmd.Context(), *project, args[0], body)
			if err != nil {
				return err
			}
			return writeWorkTask(cmd.OutOrStdout(), task, *output)
		},
	}
	command.Flags().StringVar(&action, "action", "", "task action")
	command.Flags().IntVar(&expectedVersion, "expected-version", 0, "task version read by the caller")
	command.Flags().StringVar(&note, "note", "", "activity note")
	command.Flags().StringVar(&nextStep, "next-step", "", "new next step")
	command.Flags().StringVar(&waitingReason, "waiting-reason", "", "waiting or parking reason")
	command.Flags().StringVar(&outcome, "outcome", "", "completion outcome")
	command.Flags().StringVar(&closedReason, "closed-reason", "", "close reason")
	command.Flags().StringVar(&parkedUntil, "parked-until", "", "park return time in RFC3339 format")
	command.Flags().StringVar(&reviewer, "reviewer", "", "reviewer user ID")
	_ = command.MarkFlagRequired("action")
	_ = command.MarkFlagRequired("expected-version")
	return command
}

func newTasksLogCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var summary, detail string
	command := &cobra.Command{
		Use: "log <task-id>", Short: "Append a comment or evidence entry", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			event, err := api.AddWorkTaskActivity(cmd.Context(), *project, args[0], apigen.AddWorkTaskActivityRequest{
				Summary: summary, Detail: optionalString(detail),
			})
			if err != nil {
				return err
			}
			if *output == "json" {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(event)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%d\t%s\t%s\n", event.Id, event.CreatedAt.Format(time.RFC3339), event.Summary)
			return err
		},
	}
	command.Flags().StringVar(&summary, "summary", "", "activity summary")
	command.Flags().StringVar(&detail, "detail", "", "activity detail")
	_ = command.MarkFlagRequired("summary")
	return command
}

func newTasksChecklistCommand(endpoint, cookie, output, project *string) *cobra.Command {
	checklist := &cobra.Command{Use: "checklist", Short: "Manage task checklist items", Args: cobra.NoArgs}
	checklist.AddCommand(
		&cobra.Command{
			Use: "add <task-id> <title>", Short: "Add a checklist item", Args: cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				api, err := projectClient(*endpoint, *cookie)
				if err != nil {
					return err
				}
				item, err := api.AddWorkChecklistItem(cmd.Context(), *project, args[0], apigen.AddWorkChecklistItemRequest{Title: args[1]})
				if err != nil {
					return err
				}
				return writeChecklistItem(cmd.OutOrStdout(), item, *output)
			},
		},
	)
	var title string
	var completed bool
	set := &cobra.Command{
		Use: "set <task-id> <item-id>", Short: "Rename or complete a checklist item", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			body := apigen.UpdateWorkChecklistItemRequest{}
			if cmd.Flags().Changed("title") {
				body.Title = &title
			}
			if cmd.Flags().Changed("completed") {
				body.Completed = &completed
			}
			if body.Title == nil && body.Completed == nil {
				return fmt.Errorf("provide --title or --completed")
			}
			item, err := api.UpdateWorkChecklistItem(cmd.Context(), *project, args[0], args[1], body)
			if err != nil {
				return err
			}
			return writeChecklistItem(cmd.OutOrStdout(), item, *output)
		},
	}
	set.Flags().StringVar(&title, "title", "", "new item title")
	set.Flags().BoolVar(&completed, "completed", false, "completion state")
	checklist.AddCommand(set, &cobra.Command{
		Use: "remove <task-id> <item-id>", Short: "Remove a checklist item", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			return api.DeleteWorkChecklistItem(cmd.Context(), *project, args[0], args[1])
		},
	},
	)
	return checklist
}

func newTasksDependencyCommand(endpoint, cookie, output, project *string) *cobra.Command {
	dependency := &cobra.Command{Use: "dependency", Short: "Manage task dependencies", Args: cobra.NoArgs}
	dependency.AddCommand(
		&cobra.Command{
			Use: "add <task-id> <blocker-task-id>", Short: "Add a blocker task", Args: cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				api, err := projectClient(*endpoint, *cookie)
				if err != nil {
					return err
				}
				blocker, err := uuid.Parse(args[1])
				if err != nil {
					return fmt.Errorf("invalid blocker task ID: %w", err)
				}
				item, err := api.AddWorkTaskDependency(cmd.Context(), *project, args[0], apigen.AddWorkDependencyRequest{BlockerId: blocker})
				if err != nil {
					return err
				}
				if *output == "json" {
					return json.NewEncoder(cmd.OutOrStdout()).Encode(item)
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "#%d\t%s\t%s\n", item.BlockerNumber, item.BlockerStatus, item.BlockerTitle)
				return err
			},
		},
		&cobra.Command{
			Use: "remove <task-id> <blocker-task-id>", Short: "Remove a blocker task", Args: cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				api, err := projectClient(*endpoint, *cookie)
				if err != nil {
					return err
				}
				return api.RemoveWorkTaskDependency(cmd.Context(), *project, args[0], args[1])
			},
		},
	)
	return dependency
}

func newTasksAskCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var kind, title, body, recipient string
	var options []string
	var blocking bool
	command := &cobra.Command{
		Use: "ask <task-id>", Short: "Ask a project member for a decision, answer, review or acknowledgement", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			requestKind := apigen.WorkRequestKind(kind)
			if !requestKind.Valid() {
				return fmt.Errorf("invalid request kind %q", kind)
			}
			recipientID, err := uuid.Parse(recipient)
			if err != nil {
				return fmt.Errorf("invalid recipient ID: %w", err)
			}
			request, err := api.CreateWorkTaskRequest(cmd.Context(), *project, args[0], apigen.CreateWorkRequestRequest{
				Kind: requestKind, Title: title, Body: body, RecipientId: recipientID,
				Options: optionalStrings(options), Blocking: optionalBool(blocking),
			})
			if err != nil {
				return err
			}
			return writeWorkRequest(cmd.OutOrStdout(), request, *output)
		},
	}
	command.Flags().StringVar(&kind, "kind", "question", "request kind: decision, question, review or fyi")
	command.Flags().StringVar(&title, "title", "", "request title")
	command.Flags().StringVar(&body, "body", "", "request body")
	command.Flags().StringVar(&recipient, "recipient", "", "recipient user ID")
	command.Flags().StringSliceVar(&options, "option", nil, "selectable answer, repeatable")
	command.Flags().BoolVar(&blocking, "blocking", false, "move the task to human review until the request is resolved")
	_ = command.MarkFlagRequired("title")
	_ = command.MarkFlagRequired("body")
	_ = command.MarkFlagRequired("recipient")
	return command
}

func newTasksAnswerCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var answer, verdict string
	command := &cobra.Command{
		Use: "answer <request-id>", Short: "Answer a request assigned to the current account", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			body := apigen.AnswerWorkRequestRequest{Answer: answer}
			if verdict != "" {
				value := apigen.WorkReviewVerdict(verdict)
				if !value.Valid() {
					return fmt.Errorf("invalid review verdict %q", verdict)
				}
				body.Verdict = &value
			}
			request, err := api.AnswerWorkRequest(cmd.Context(), *project, args[0], body)
			if err != nil {
				return err
			}
			return writeWorkRequest(cmd.OutOrStdout(), request, *output)
		},
	}
	command.Flags().StringVar(&answer, "answer", "", "answer text")
	command.Flags().StringVar(&verdict, "verdict", "", "approve or revise an execution submitted for review")
	_ = command.MarkFlagRequired("answer")
	return command
}

func newTasksWithdrawCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var reason string
	command := &cobra.Command{
		Use: "withdraw <request-id>", Short: "Withdraw a request", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			request, err := api.WithdrawWorkRequest(cmd.Context(), *project, args[0], apigen.WithdrawWorkRequestRequest{Reason: reason})
			if err != nil {
				return err
			}
			return writeWorkRequest(cmd.OutOrStdout(), request, *output)
		},
	}
	command.Flags().StringVar(&reason, "reason", "", "withdrawal reason")
	_ = command.MarkFlagRequired("reason")
	return command
}

func writeWorkTaskPage(w io.Writer, page apigen.WorkTaskPage, format string) error {
	if format == "json" {
		return json.NewEncoder(w).Encode(page)
	}
	if format != "table" {
		return fmt.Errorf("unsupported output format %q (choose table or json)", format)
	}
	writer := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(writer, "ID\tNUMBER\tSTATUS\tPRIORITY\tOWNER\tVERSION\tTITLE"); err != nil {
		return err
	}
	for _, task := range page.Tasks {
		owner := "-"
		if task.OwnerId != nil {
			owner = task.OwnerId.String()
		}
		if _, err := fmt.Fprintf(writer, "%s\t#%d\t%s\t%s\t%s\t%d\t%s\n", task.Id, task.Number, task.Status, task.Priority, owner, task.Version, task.Title); err != nil {
			return err
		}
	}
	return writer.Flush()
}

func writeWorkTask(w io.Writer, task apigen.WorkTask, format string) error {
	if format == "json" {
		return json.NewEncoder(w).Encode(task)
	}
	if format != "table" {
		return fmt.Errorf("unsupported output format %q (choose table or json)", format)
	}
	owner := "-"
	if task.OwnerId != nil {
		owner = task.OwnerId.String()
	}
	_, err := fmt.Fprintf(w, "ID\t%s\nNUMBER\t#%d\nSTATUS\t%s\nPRIORITY\t%s\nOWNER\t%s\nVERSION\t%d\nTITLE\t%s\nNEXT STEP\t%s\n",
		task.Id, task.Number, task.Status, task.Priority, owner, task.Version, task.Title, task.NextStep)
	return err
}

func writeWorkTaskDetail(w io.Writer, detail apigen.WorkTaskDetail, format string) error {
	if format == "json" {
		return json.NewEncoder(w).Encode(detail)
	}
	if format != "table" {
		return fmt.Errorf("unsupported output format %q (choose table or json)", format)
	}
	if err := writeWorkTask(w, detail.Task, format); err != nil {
		return err
	}
	if len(detail.Task.Tags) > 0 {
		if _, err := fmt.Fprintf(w, "TAGS\t%s\n", strings.Join(detail.Task.Tags, ", ")); err != nil {
			return err
		}
	}
	if detail.Task.Description != "" {
		if _, err := fmt.Fprintf(w, "DESCRIPTION\t%s\n", detail.Task.Description); err != nil {
			return err
		}
	}
	if detail.Task.Outcome != "" {
		if _, err := fmt.Fprintf(w, "OUTCOME\t%s\n", detail.Task.Outcome); err != nil {
			return err
		}
	}
	if len(detail.AvailableActions) > 0 {
		actions := make([]string, 0, len(detail.AvailableActions))
		for _, action := range detail.AvailableActions {
			actions = append(actions, string(action))
		}
		if _, err := fmt.Fprintf(w, "ACTIONS\t%s\n", strings.Join(actions, ", ")); err != nil {
			return err
		}
	}
	if len(detail.Knowledge) > 0 {
		if _, err := fmt.Fprintln(w, "\nKNOWLEDGE"); err != nil {
			return err
		}
		for _, ref := range detail.Knowledge {
			if _, err := fmt.Fprintf(w, "%s\tv%d\t%s\n", ref.Id, ref.EntryVersion, ref.Title); err != nil {
				return err
			}
		}
	}
	if len(detail.Checklist) > 0 {
		if _, err := fmt.Fprintln(w, "\nCHECKLIST"); err != nil {
			return err
		}
		for _, item := range detail.Checklist {
			mark := "[ ]"
			if item.CompletedAt != nil {
				mark = "[x]"
			}
			if _, err := fmt.Fprintf(w, "%s\t%d\t%s\t%s\n", mark, item.Position, item.Id, item.Title); err != nil {
				return err
			}
		}
	}
	if len(detail.Dependencies) > 0 {
		if _, err := fmt.Fprintln(w, "\nDEPENDENCIES"); err != nil {
			return err
		}
		for _, dependency := range detail.Dependencies {
			if _, err := fmt.Fprintf(w, "#%d\t%s\t%s\t%s\n", dependency.BlockerNumber, dependency.BlockerStatus, dependency.BlockerId, dependency.BlockerTitle); err != nil {
				return err
			}
		}
	}
	if len(detail.Requests) > 0 {
		if _, err := fmt.Fprintln(w, "\nREQUESTS"); err != nil {
			return err
		}
		for _, request := range detail.Requests {
			if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", request.Id, request.Status, request.Kind, request.Title, request.Answer); err != nil {
				return err
			}
		}
	}
	if len(detail.Activity) > 0 {
		if _, err := fmt.Fprintln(w, "\nACTIVITY"); err != nil {
			return err
		}
		for _, event := range detail.Activity {
			actor := "-"
			if event.ActorEmail != nil {
				actor = *event.ActorEmail
			}
			if _, err := fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", event.Id, event.CreatedAt.Format(time.RFC3339), actor, event.Kind, event.Summary); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeChecklistItem(w io.Writer, item apigen.WorkChecklistItem, format string) error {
	if format == "json" {
		return json.NewEncoder(w).Encode(item)
	}
	if format != "table" {
		return fmt.Errorf("unsupported output format %q (choose table or json)", format)
	}
	_, err := fmt.Fprintf(w, "ID\t%s\nPOSITION\t%d\nTITLE\t%s\nCOMPLETED\t%t\n", item.Id, item.Position, item.Title, item.CompletedAt != nil)
	return err
}

func writeWorkRequest(w io.Writer, request apigen.WorkRequest, format string) error {
	if format == "json" {
		return json.NewEncoder(w).Encode(request)
	}
	if format != "table" {
		return fmt.Errorf("unsupported output format %q (choose table or json)", format)
	}
	_, err := fmt.Fprintf(w, "ID\t%s\nKIND\t%s\nSTATUS\t%s\nTITLE\t%s\nBLOCKING\t%t\nANSWER\t%s\n",
		request.Id, request.Kind, request.Status, request.Title, request.Blocking, request.Answer)
	return err
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func optionalStrings(values []string) *[]string {
	if len(values) == 0 {
		return nil
	}
	return &values
}

func optionalBool(value bool) *bool {
	if !value {
		return nil
	}
	return &value
}

func optionalInt(value int) *int {
	if value == 0 {
		return nil
	}
	return &value
}

func optionalUUID(value, field string) (*uuid.UUID, error) {
	if value == "" {
		return nil, nil
	}
	parsed, err := uuid.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("invalid %s ID: %w", field, err)
	}
	return &parsed, nil
}

func optionalTime(value, field string) (*time.Time, error) {
	if value == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, fmt.Errorf("invalid %s time %q: %w", field, value, err)
	}
	return &parsed, nil
}
