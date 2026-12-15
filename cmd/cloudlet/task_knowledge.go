package main

import (
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/wendaining/cloudlet/internal/apigen"
)

func newTaskKnowledgeCommand(endpoint, cookie, project *string) *cobra.Command {
	root := &cobra.Command{Use: "knowledge", Short: "Manage the knowledge versions included in a task", Args: cobra.NoArgs}
	var taskVersion, entryVersion int
	root.PersistentFlags().IntVar(&taskVersion, "expected-version", 0, "task version read by the caller")
	if err := root.MarkPersistentFlagRequired("expected-version"); err != nil {
		panic(err)
	}
	pin := &cobra.Command{Use: "pin TASK_ID ENTRY_ID", Short: "Pin the selected knowledge version to a task", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		entry, err := uuid.Parse(args[1])
		if err != nil || entry == uuid.Nil {
			return errors.New("provide a nonzero entry UUID")
		}
		if entryVersion < 1 || taskVersion < 1 {
			return errors.New("entry and task versions must be positive")
		}
		api, err := projectClient(*endpoint, *cookie)
		if err != nil {
			return err
		}
		ref, err := api.PinWorkKnowledge(cmd.Context(), *project, args[0], apigen.PinWorkKnowledgeRequest{EntryId: entry, EntryVersion: entryVersion, ExpectedVersion: taskVersion})
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(ref)
	}}
	pin.Flags().IntVar(&entryVersion, "entry-version", 0, "knowledge version reviewed by the caller")
	if err := pin.MarkFlagRequired("entry-version"); err != nil {
		panic(err)
	}
	unpin := &cobra.Command{Use: "unpin TASK_ID REFERENCE_ID", Short: "Remove one reference from a task", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		if taskVersion < 1 {
			return errors.New("task version must be positive")
		}
		api, err := projectClient(*endpoint, *cookie)
		if err != nil {
			return err
		}
		if err := api.UnpinWorkKnowledge(cmd.Context(), *project, args[0], args[1], taskVersion); err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]string{"removed": args[1]})
	}}
	root.AddCommand(pin, unpin)
	return root
}
