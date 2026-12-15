package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func newGoalsCommand() *cobra.Command {
	var endpoint, cookie, output, project string
	goals := &cobra.Command{Use: "goals", Short: "Manage project goals and reviews", Args: cobra.NoArgs}
	goals.PersistentFlags().StringVar(&endpoint, "endpoint", "http://127.0.0.1:8080", "management API endpoint")
	goals.PersistentFlags().StringVar(&cookie, "cookie", os.Getenv("CLOUDLET_COOKIE"), "authenticated session Cookie header (or CLOUDLET_COOKIE)")
	goals.PersistentFlags().StringVar(&output, "output", "table", "output format: table or json")
	goals.PersistentFlags().StringVar(&project, "project", "", "project ID")
	_ = goals.MarkPersistentFlagRequired("project")
	goals.AddCommand(
		newGoalsListCommand(&endpoint, &cookie, &output, &project),
		newGoalsCreateCommand(&endpoint, &cookie, &output, &project),
		newGoalsGetCommand(&endpoint, &cookie, &output, &project),
		newGoalsUpdateCommand(&endpoint, &cookie, &output, &project),
		newGoalsLinkCommand(&endpoint, &cookie, &project),
		newGoalsReviewCommand(&endpoint, &cookie, &output, &project),
	)
	return goals
}

func newGoalsListCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var status, query string
	command := &cobra.Command{
		Use: "list", Short: "List project goals", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			params := &apigen.ListWorkGoalsParams{Q: optionalString(query)}
			if status != "" {
				value := apigen.WorkGoalStatus(status)
				if !value.Valid() {
					return fmt.Errorf("invalid goal status %q", status)
				}
				params.Status = &value
			}
			goals, err := api.ListWorkGoals(cmd.Context(), *project, params)
			if err != nil {
				return err
			}
			return writeWorkGoals(cmd.OutOrStdout(), goals, *output)
		},
	}
	command.Flags().StringVar(&status, "status", "", "goal status: active, paused, achieved or closed")
	command.Flags().StringVar(&query, "query", "", "search title, description and outcome")
	return command
}

func newGoalsCreateCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var title, description, outcome, owner, due string
	var tags []string
	command := &cobra.Command{
		Use: "create", Short: "Create a goal", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			body := apigen.CreateWorkGoalRequest{
				Title: title, Description: optionalString(description), Outcome: optionalString(outcome),
			}
			if body.OwnerId, err = optionalUUID(owner, "owner"); err != nil {
				return err
			}
			if body.DueAt, err = optionalTime(due, "due"); err != nil {
				return err
			}
			if len(tags) > 0 {
				body.Tags = &tags
			}
			goal, err := api.CreateWorkGoal(cmd.Context(), *project, body)
			if err != nil {
				return err
			}
			return writeWorkGoal(cmd.OutOrStdout(), goal, *output)
		},
	}
	command.Flags().StringVar(&title, "title", "", "goal title")
	command.Flags().StringVar(&description, "description", "", "goal description")
	command.Flags().StringVar(&outcome, "outcome", "", "measurable outcome")
	command.Flags().StringVar(&owner, "owner", "", "owner user ID")
	command.Flags().StringVar(&due, "due", "", "due time in RFC3339 format")
	command.Flags().StringSliceVar(&tags, "tag", nil, "goal tag, repeatable")
	_ = command.MarkFlagRequired("title")
	return command
}

func newGoalsGetCommand(endpoint, cookie, output, project *string) *cobra.Command {
	return &cobra.Command{
		Use: "get <goal-id>", Short: "Show a goal with linked tasks and reviews", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			detail, err := api.GetWorkGoal(cmd.Context(), *project, args[0])
			if err != nil {
				return err
			}
			return writeWorkGoalDetail(cmd.OutOrStdout(), detail, *output)
		},
	}
}

func newGoalsUpdateCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var expectedVersion int
	var title, description, outcome, status, owner, due string
	var clearDue bool
	var tags []string
	var reviewAgent, firstReview string
	var minutes int
	var stopReviews bool
	command := &cobra.Command{
		Use: "update <goal-id>", Short: "Update a goal", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			body := apigen.UpdateWorkGoalRequest{ExpectedVersion: expectedVersion, ClearDueAt: optionalBool(clearDue)}
			changed := clearDue
			if stopReviews {
				body.StopReviews = &stopReviews
				changed = true
			}
			if cmd.Flags().Changed("review-minutes") {
				next, err := optionalTime(firstReview, "first-review")
				if err != nil {
					return err
				}
				body.ReviewPlan = &apigen.ReviewPlan{Agent: reviewAgent, Minutes: minutes, NextAt: next}
				changed = true
			} else if cmd.Flags().Changed("first-review") {
				return fmt.Errorf("--first-review requires --review-minutes and --review-agent")
			}
			if cmd.Flags().Changed("title") {
				body.Title = &title
				changed = true
			}
			if cmd.Flags().Changed("description") {
				body.Description = &description
				changed = true
			}
			if cmd.Flags().Changed("outcome") {
				body.Outcome = &outcome
				changed = true
			}
			if cmd.Flags().Changed("status") {
				value := apigen.WorkGoalStatus(status)
				if !value.Valid() {
					return fmt.Errorf("invalid goal status %q", status)
				}
				body.Status = &value
				changed = true
			}
			if cmd.Flags().Changed("owner") {
				if body.OwnerId, err = optionalUUID(owner, "owner"); err != nil {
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
			if cmd.Flags().Changed("tag") {
				body.Tags = &tags
				changed = true
			}
			if !changed {
				return fmt.Errorf("provide at least one goal field to update")
			}
			goal, err := api.UpdateWorkGoal(cmd.Context(), *project, args[0], body)
			if err != nil {
				return err
			}
			return writeWorkGoal(cmd.OutOrStdout(), goal, *output)
		},
	}
	command.Flags().IntVar(&expectedVersion, "expected-version", 0, "goal version read by the caller")
	command.Flags().StringVar(&title, "title", "", "goal title")
	command.Flags().StringVar(&description, "description", "", "goal description")
	command.Flags().StringVar(&outcome, "outcome", "", "measurable outcome")
	command.Flags().StringVar(&status, "status", "", "goal status")
	command.Flags().StringVar(&owner, "owner", "", "owner user ID")
	command.Flags().StringVar(&due, "due", "", "due time in RFC3339 format")
	command.Flags().BoolVar(&clearDue, "clear-due", false, "remove the due time")
	command.Flags().StringSliceVar(&tags, "tag", nil, "replace tags")
	command.Flags().StringVar(&reviewAgent, "review-agent", "", "local executor name for automated reviews")
	command.Flags().IntVar(&minutes, "review-minutes", 0, "minutes between reviews")
	command.Flags().StringVar(&firstReview, "first-review", "", "first review in RFC3339 format; omit for immediate review")
	command.Flags().BoolVar(&stopReviews, "stop-reviews", false, "stop creating new review tasks")
	command.MarkFlagsRequiredTogether("review-agent", "review-minutes")
	command.MarkFlagsMutuallyExclusive("review-minutes", "stop-reviews")
	_ = command.MarkFlagRequired("expected-version")
	return command
}

func newGoalsLinkCommand(endpoint, cookie, project *string) *cobra.Command {
	link := &cobra.Command{Use: "link", Short: "Link or unlink a goal task", Args: cobra.NoArgs}
	link.AddCommand(
		&cobra.Command{
			Use: "add <goal-id> <task-id>", Short: "Link a task to a goal", Args: cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				api, err := projectClient(*endpoint, *cookie)
				if err != nil {
					return err
				}
				return api.LinkWorkGoalTask(cmd.Context(), *project, args[0], args[1])
			},
		},
		&cobra.Command{
			Use: "remove <goal-id> <task-id>", Short: "Unlink a task from a goal", Args: cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				api, err := projectClient(*endpoint, *cookie)
				if err != nil {
					return err
				}
				return api.UnlinkWorkGoalTask(cmd.Context(), *project, args[0], args[1])
			},
		},
	)
	return link
}

func newGoalsReviewCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var assessment, summary, nextAction string
	command := &cobra.Command{
		Use: "review <goal-id>", Short: "Record a goal review", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			value := apigen.WorkGoalAssessment(assessment)
			if !value.Valid() {
				return fmt.Errorf("invalid assessment %q", assessment)
			}
			review, err := api.CreateWorkGoalReview(cmd.Context(), *project, args[0], apigen.CreateWorkGoalReviewRequest{
				Assessment: value, Summary: summary, NextAction: optionalString(nextAction),
			})
			if err != nil {
				return err
			}
			if *output == "json" {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(review)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\t%s\n", review.Id, review.CreatedAt.Format(time.RFC3339), review.Assessment, review.Summary)
			return err
		},
	}
	command.Flags().StringVar(&assessment, "assessment", "", "assessment: on_track, at_risk or off_track")
	command.Flags().StringVar(&summary, "summary", "", "review summary")
	command.Flags().StringVar(&nextAction, "next-action", "", "next action")
	_ = command.MarkFlagRequired("assessment")
	_ = command.MarkFlagRequired("summary")
	return command
}

func writeWorkGoals(w io.Writer, goals []apigen.WorkGoal, format string) error {
	if format == "json" {
		return json.NewEncoder(w).Encode(goals)
	}
	if format != "table" {
		return fmt.Errorf("unsupported output format %q (choose table or json)", format)
	}
	writer := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(writer, "ID\tSTATUS\tTASKS\tVERSION\tDUE\tTITLE"); err != nil {
		return err
	}
	for _, goal := range goals {
		due := "-"
		if goal.DueAt != nil {
			due = goal.DueAt.Format(time.RFC3339)
		}
		if _, err := fmt.Fprintf(writer, "%s\t%s\t%d/%d\t%d\t%s\t%s\n",
			goal.Id, goal.Status, goal.CompletedTaskCount, goal.TaskCount, goal.Version, due, goal.Title); err != nil {
			return err
		}
	}
	return writer.Flush()
}

func writeWorkGoal(w io.Writer, goal apigen.WorkGoal, format string) error {
	if format == "json" {
		return json.NewEncoder(w).Encode(goal)
	}
	if format != "table" {
		return fmt.Errorf("unsupported output format %q (choose table or json)", format)
	}
	due := "-"
	if goal.DueAt != nil {
		due = goal.DueAt.Format(time.RFC3339)
	}
	owner := "-"
	if goal.OwnerId != nil {
		owner = goal.OwnerId.String()
	}
	_, err := fmt.Fprintf(w, "ID\t%s\nSTATUS\t%s\nVERSION\t%d\nOWNER\t%s\nDUE\t%s\nTASKS\t%d/%d\nTITLE\t%s\nOUTCOME\t%s\n",
		goal.Id, goal.Status, goal.Version, owner, due, goal.CompletedTaskCount, goal.TaskCount, goal.Title, goal.Outcome)
	if err == nil && goal.ReviewPlan != nil {
		p := goal.ReviewPlan
		if p.NextAt == nil {
			return fmt.Errorf("goal %s is missing its next review time", goal.Id)
		}
		_, err = fmt.Fprintf(w, "REVIEW AGENT\t%s\nINTERVAL\t%d minutes\nNEXT REVIEW\t%s\nISSUED\t%d\n", p.Agent, p.Minutes, p.NextAt.Format(time.RFC3339), goal.ReviewCount)
	}
	return err
}

func writeWorkGoalDetail(w io.Writer, detail apigen.WorkGoalDetail, format string) error {
	if format == "json" {
		return json.NewEncoder(w).Encode(detail)
	}
	if err := writeWorkGoal(w, detail.Goal, format); err != nil {
		return err
	}
	if len(detail.Tasks) > 0 {
		if _, err := fmt.Fprintln(w, "\nTASKS"); err != nil {
			return err
		}
		for _, task := range detail.Tasks {
			if _, err := fmt.Fprintf(w, "%s\t#%d\t%s\t%s\n", task.Id, task.Number, task.Status, task.Title); err != nil {
				return err
			}
		}
	}
	if len(detail.Reviews) > 0 {
		if _, err := fmt.Fprintln(w, "\nREVIEWS"); err != nil {
			return err
		}
		for _, review := range detail.Reviews {
			if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", review.CreatedAt.Format(time.RFC3339), review.Assessment, review.Summary, review.NextAction); err != nil {
				return err
			}
		}
	}
	return nil
}
