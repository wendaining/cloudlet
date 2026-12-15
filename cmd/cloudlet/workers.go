package main

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

func newWorkersCommand() *cobra.Command {
	var endpoint, cookie, project string
	root := &cobra.Command{Use: "workers", Short: "List project Workers, inspect and stop specific versions", Args: cobra.NoArgs}
	root.PersistentFlags().StringVar(&endpoint, "endpoint", "http://127.0.0.1:8080", "management API endpoint")
	root.PersistentFlags().StringVar(&cookie, "cookie", os.Getenv("CLOUDLET_COOKIE"), "authenticated session Cookie header (or CLOUDLET_COOKIE)")
	root.PersistentFlags().StringVar(&project, "project", "", "project ID")
	if err := root.MarkPersistentFlagRequired("project"); err != nil {
		panic(err)
	}
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		id, err := uuid.Parse(project)
		if err != nil || id == uuid.Nil {
			return errors.New("provide a nonzero project UUID")
		}
		project = id.String()
		return nil
	}
	root.AddCommand(&cobra.Command{Use: "list", Short: "Read Worker state and latest operations", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		api, err := projectClient(endpoint, cookie)
		if err != nil {
			return err
		}
		resources, err := api.GetProjectResources(cmd.Context(), project)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(resources.Workers)
	}})
	version := func(cmd *cobra.Command, args []string) error {
		id, err := uuid.Parse(args[0])
		if err != nil || id == uuid.Nil {
			return errors.New("provide a nonzero deployment UUID")
		}
		api, err := projectClient(endpoint, cookie)
		if err != nil {
			return err
		}
		if cmd.Name() == "stop" {
			op, err := api.StopWorkerDeployment(cmd.Context(), project, id.String())
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(op)
		}
		item, err := api.GetWorkerDeployment(cmd.Context(), project, id.String())
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(item)
	}
	root.AddCommand(
		&cobra.Command{Use: "get DEPLOYMENT_ID", Short: "Inspect a Worker deployment", Args: cobra.ExactArgs(1), RunE: version},
		&cobra.Command{Use: "stop DEPLOYMENT_ID", Short: "Stop the specified active or staged deployment and retain its data", Args: cobra.ExactArgs(1), RunE: version},
	)
	return root
}
