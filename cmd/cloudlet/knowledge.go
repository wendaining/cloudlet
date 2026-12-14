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

func newKnowledgeCommand() *cobra.Command {
	var endpoint, cookie, output, project string
	knowledge := &cobra.Command{Use: "knowledge", Short: "Manage project knowledge entries", Args: cobra.NoArgs}
	knowledge.PersistentFlags().StringVar(&endpoint, "endpoint", "http://127.0.0.1:8080", "management API endpoint")
	knowledge.PersistentFlags().StringVar(&cookie, "cookie", os.Getenv("CLOUDLET_COOKIE"), "authenticated session Cookie header (or CLOUDLET_COOKIE)")
	knowledge.PersistentFlags().StringVar(&output, "output", "table", "output format: table or json")
	knowledge.PersistentFlags().StringVar(&project, "project", "", "project ID")
	_ = knowledge.MarkPersistentFlagRequired("project")
	knowledge.AddCommand(
		newKnowledgeListCommand(&endpoint, &cookie, &output, &project),
		newKnowledgeCreateCommand(&endpoint, &cookie, &output, &project),
		newKnowledgeGetCommand(&endpoint, &cookie, &output, &project),
		newKnowledgeUpdateCommand(&endpoint, &cookie, &output, &project),
	)
	return knowledge
}

func newKnowledgeListCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var query, tag, cursor string
	var includeArchived bool
	var limit int
	command := &cobra.Command{
		Use: "list", Short: "List project knowledge", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			params := &apigen.ListWorkKnowledgeParams{
				Q: optionalString(query), Tag: optionalString(tag), IncludeArchived: optionalBool(includeArchived),
				Limit: optionalInt(limit),
			}
			if cursor != "" {
				value, err := uuid.Parse(cursor)
				if err != nil {
					return fmt.Errorf("invalid cursor: %w", err)
				}
				params.Cursor = &value
			}
			page, err := api.ListWorkKnowledge(cmd.Context(), *project, params)
			if err != nil {
				return err
			}
			return writeKnowledgePage(cmd.OutOrStdout(), page, *output)
		},
	}
	command.Flags().StringVar(&query, "query", "", "search title and body")
	command.Flags().StringVar(&tag, "tag", "", "required tag")
	command.Flags().BoolVar(&includeArchived, "include-archived", false, "include archived entries")
	command.Flags().StringVar(&cursor, "cursor", "", "next cursor returned by the previous page")
	command.Flags().IntVar(&limit, "limit", 50, "page size from 1 to 100")
	return command
}

func newKnowledgeCreateCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var title, body, owner, sourceTask string
	var tags []string
	command := &cobra.Command{
		Use: "create", Short: "Create a knowledge entry", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			request := apigen.CreateWorkKnowledgeRequest{Title: title, Body: body}
			if request.OwnerId, err = optionalUUID(owner, "owner"); err != nil {
				return err
			}
			if request.SourceTaskId, err = optionalUUID(sourceTask, "source task"); err != nil {
				return err
			}
			if len(tags) > 0 {
				request.Tags = &tags
			}
			entry, err := api.CreateWorkKnowledge(cmd.Context(), *project, request)
			if err != nil {
				return err
			}
			return writeKnowledgeEntry(cmd.OutOrStdout(), entry, *output)
		},
	}
	command.Flags().StringVar(&title, "title", "", "entry title")
	command.Flags().StringVar(&body, "body", "", "entry body")
	command.Flags().StringVar(&owner, "owner", "", "maintainer user ID")
	command.Flags().StringVar(&sourceTask, "source-task", "", "source task ID")
	command.Flags().StringSliceVar(&tags, "tag", nil, "entry tag, repeatable")
	_ = command.MarkFlagRequired("title")
	_ = command.MarkFlagRequired("body")
	return command
}

func newKnowledgeGetCommand(endpoint, cookie, output, project *string) *cobra.Command {
	return &cobra.Command{
		Use: "get <entry-id>", Short: "Show a knowledge entry", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			entry, err := api.GetWorkKnowledge(cmd.Context(), *project, args[0])
			if err != nil {
				return err
			}
			return writeKnowledgeEntry(cmd.OutOrStdout(), entry, *output)
		},
	}
}

func newKnowledgeUpdateCommand(endpoint, cookie, output, project *string) *cobra.Command {
	var expectedVersion int
	var title, body, owner string
	var tags []string
	var archive, unarchive bool
	command := &cobra.Command{
		Use: "update <entry-id>", Short: "Update or archive a knowledge entry", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, err := projectClient(*endpoint, *cookie)
			if err != nil {
				return err
			}
			if archive && unarchive {
				return fmt.Errorf("--archive and --unarchive cannot be combined")
			}
			request := apigen.UpdateWorkKnowledgeRequest{ExpectedVersion: expectedVersion}
			changed := false
			if cmd.Flags().Changed("title") {
				request.Title = &title
				changed = true
			}
			if cmd.Flags().Changed("body") {
				request.Body = &body
				changed = true
			}
			if cmd.Flags().Changed("owner") {
				if request.OwnerId, err = optionalUUID(owner, "owner"); err != nil {
					return err
				}
				changed = true
			}
			if cmd.Flags().Changed("tag") {
				request.Tags = &tags
				changed = true
			}
			if archive {
				value := true
				request.Archived = &value
				changed = true
			}
			if unarchive {
				value := false
				request.Archived = &value
				changed = true
			}
			if !changed {
				return fmt.Errorf("provide at least one knowledge field to update")
			}
			entry, err := api.UpdateWorkKnowledge(cmd.Context(), *project, args[0], request)
			if err != nil {
				return err
			}
			return writeKnowledgeEntry(cmd.OutOrStdout(), entry, *output)
		},
	}
	command.Flags().IntVar(&expectedVersion, "expected-version", 0, "entry version read by the caller")
	command.Flags().StringVar(&title, "title", "", "entry title")
	command.Flags().StringVar(&body, "body", "", "entry body")
	command.Flags().StringVar(&owner, "owner", "", "maintainer user ID")
	command.Flags().StringSliceVar(&tags, "tag", nil, "replace tags")
	command.Flags().BoolVar(&archive, "archive", false, "archive the entry")
	command.Flags().BoolVar(&unarchive, "unarchive", false, "restore an archived entry")
	_ = command.MarkFlagRequired("expected-version")
	return command
}

func writeKnowledgePage(w io.Writer, page apigen.WorkKnowledgePage, format string) error {
	if format == "json" {
		return json.NewEncoder(w).Encode(page)
	}
	if format != "table" {
		return fmt.Errorf("unsupported output format %q (choose table or json)", format)
	}
	writer := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(writer, "ID\tVERSION\tARCHIVED\tUPDATED\tTITLE"); err != nil {
		return err
	}
	for _, entry := range page.Entries {
		archived := "-"
		if entry.ArchivedAt != nil {
			archived = entry.ArchivedAt.Format(time.RFC3339)
		}
		if _, err := fmt.Fprintf(writer, "%s\t%d\t%s\t%s\t%s\n", entry.Id, entry.Version, archived, entry.UpdatedAt.Format(time.RFC3339), entry.Title); err != nil {
			return err
		}
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	if page.NextCursor != nil {
		_, err := fmt.Fprintf(w, "NEXT CURSOR\t%s\n", page.NextCursor)
		return err
	}
	return nil
}

func writeKnowledgeEntry(w io.Writer, entry apigen.WorkKnowledgeEntry, format string) error {
	if format == "json" {
		return json.NewEncoder(w).Encode(entry)
	}
	if format != "table" {
		return fmt.Errorf("unsupported output format %q (choose table or json)", format)
	}
	owner := "-"
	if entry.OwnerId != nil {
		owner = entry.OwnerId.String()
	}
	if _, err := fmt.Fprintf(w, "ID\t%s\nVERSION\t%d\nOWNER\t%s\nUPDATED\t%s\nTITLE\t%s\nTAGS\t%s\n\n%s\n",
		entry.Id, entry.Version, owner, entry.UpdatedAt.Format(time.RFC3339), entry.Title,
		strings.Join(entry.Tags, ", "), entry.Body); err != nil {
		return err
	}
	return nil
}
