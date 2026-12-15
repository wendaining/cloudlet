package main

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func newTaskResourcesCommand(endpoint, cookie, project *string) *cobra.Command {
	root := &cobra.Command{Use: "resources", Short: "Inspect resource ownership and task cleanup", Args: cobra.NoArgs}
	list := &cobra.Command{Use: "list [task-id]", Short: "List project or task resources as JSON", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		api, err := projectClient(*endpoint, *cookie)
		if err != nil {
			return err
		}
		var query apigen.ListWorkResourcesParams
		if len(args) == 1 {
			if query.TaskId, err = optionalUUID(args[0], "task"); err != nil {
				return err
			}
		}
		result, err := api.ListWorkResources(cmd.Context(), *project, &query)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}}
	var attachReason, changeReason, target string
	var temporary bool
	var version int
	attach := &cobra.Command{Use: "attach <task-id> <kind> <reference>", Short: "Register a project resource for a task", Args: cobra.ExactArgs(3), RunE: func(cmd *cobra.Command, args []string) error {
		api, err := projectClient(*endpoint, *cookie)
		if err != nil {
			return err
		}
		kind := apigen.WorkResourceKind(args[1])
		if !kind.Valid() {
			return fmt.Errorf("invalid resource type %q", kind)
		}
		result, err := api.AttachWorkResource(cmd.Context(), *project, args[0], apigen.AttachWorkResourceRequest{Kind: kind, Reference: args[2], Temporary: &temporary, Reason: attachReason})
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}}
	attach.Flags().StringVar(&attachReason, "reason", "", "why the task needs this resource")
	attach.Flags().BoolVar(&temporary, "temporary", false, "stop this container execution or browser session when no task uses it")
	change := &cobra.Command{Use: "manage <resource-id> <action>", Short: "Borrow, return, transfer, retain, inspect or release a resource", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		api, err := projectClient(*endpoint, *cookie)
		if err != nil {
			return err
		}
		action := apigen.WorkResourceAction(args[1])
		if !action.Valid() {
			return fmt.Errorf("invalid resource action %q", action)
		}
		task, err := optionalUUID(target, "task")
		if err != nil {
			return err
		}
		result, err := api.ManageWorkResource(cmd.Context(), *project, args[0], apigen.ManageWorkResourceRequest{Action: action, Reason: changeReason, TaskId: task, ExpectedVersion: version})
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	}}
	change.Flags().StringVar(&changeReason, "reason", "", "reason for the change")
	change.Flags().StringVar(&target, "task", "", "task borrowing, returning or receiving the resource")
	change.Flags().IntVar(&version, "expected-version", 0, "last read resource version")
	for _, cmd := range []*cobra.Command{attach, change} {
		if err := cmd.MarkFlagRequired("reason"); err != nil {
			panic(err)
		}
	}
	if err := change.MarkFlagRequired("expected-version"); err != nil {
		panic(err)
	}
	root.AddCommand(list, attach, change)
	return root
}
