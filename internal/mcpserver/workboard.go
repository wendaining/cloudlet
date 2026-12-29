package mcpserver

import (
	"context"
	"fmt"
	"reflect"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/wendaining/cloudlet/internal/apigen"
	"github.com/wendaining/cloudlet/pkg/client"
)

// UUIDs are fixed arrays in Go, but the management API represents them as strings.
func boardSchema[T any]() *jsonschema.Schema {
	schema, err := jsonschema.For[T](&jsonschema.ForOptions{
		TypeSchemas: map[reflect.Type]*jsonschema.Schema{
			reflect.TypeFor[uuid.UUID](): {Type: "string", Format: "uuid"},
		},
	})
	if err != nil {
		panic(fmt.Errorf("build workboard schema for %v: %w", reflect.TypeFor[T](), err))
	}
	return schema
}

func boardTool[In, Out any](server *mcp.Server, endpoint, name, description string, call func(context.Context, *client.Client, In) (Out, error)) {
	tool := &mcp.Tool{Name: name, Description: description, InputSchema: boardSchema[In](), OutputSchema: boardSchema[Out]()}
	mcp.AddTool(server, tool, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		api, err := requestClient(endpoint, req)
		if err != nil {
			var zero Out
			return nil, zero, err
		}
		output, err := call(ctx, api, in)
		return nil, output, err
	})
}

type goalList struct {
	Goals []apigen.WorkGoal `json:"goals"`
}
type workReceipt struct {
	Updated bool `json:"updated"`
}
type taskRef struct {
	projectInput
	TaskID string `json:"task_id"`
}
type planRef struct {
	projectInput
	PlanID string `json:"plan_id"`
}
type checklistRef struct {
	projectInput
	TaskID string `json:"task_id"`
	ItemID string `json:"item_id"`
}
type dependencyRef struct {
	projectInput
	TaskID    string `json:"task_id"`
	BlockerID string `json:"blocker_id"`
}
type requestRef struct {
	projectInput
	RequestID string `json:"request_id"`
}
type goalRef struct {
	projectInput
	GoalID string `json:"goal_id"`
}
type goalTaskRef struct {
	projectInput
	GoalID string `json:"goal_id"`
	TaskID string `json:"task_id"`
}
type entryRef struct {
	projectInput
	EntryID string `json:"entry_id"`
}

func registerWorkboardTools(server *mcp.Server, endpoint string) {
	boardTool(server, endpoint, "create_work_plan", "Queue up to 200 tasks atomically. Reuse the request_id UUID for retries. Each key may depend on other keys via depends_on. Unassigned tasks share the agents list.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			apigen.CreateWorkPlanRequest
		}) (apigen.WorkPlanDetail, error) {
			return api.CreateWorkPlan(ctx, in.ProjectID, in.CreateWorkPlanRequest)
		})
	boardTool(server, endpoint, "list_work_plans", "List project task groups with progress, concurrency and settings versions.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			apigen.ListWorkPlansParams
		}) (apigen.WorkPlanPage, error) {
			return api.ListWorkPlans(ctx, in.ProjectID, &in.ListWorkPlansParams)
		})
	boardTool(server, endpoint, "get_work_plan", "Inspect the current graph, open requests and latest execution of each task.",
		func(ctx context.Context, api *client.Client, in planRef) (apigen.WorkPlanDetail, error) {
			return api.GetWorkPlan(ctx, in.ProjectID, in.PlanID)
		})
	boardTool(server, endpoint, "update_work_plan", "Set max_parallel or state with the current expected_version. Paused holds new claims. Stopped also revokes active leases. Running resumes dispatch.",
		func(ctx context.Context, api *client.Client, in struct {
			planRef
			apigen.UpdateWorkPlanRequest
		}) (apigen.WorkPlanDetail, error) {
			return api.UpdateWorkPlan(ctx, in.ProjectID, in.PlanID, in.UpdateWorkPlanRequest)
		})
	boardTool(server, endpoint, "list_work_executors", "List this account's project queues and the most recent polls or renewals. A recent poll does not guarantee a live process.",
		func(ctx context.Context, api *client.Client, in projectInput) (apigen.WorkExecutors, error) {
			return api.ListWorkExecutors(ctx, in.ProjectID)
		})
	boardTool(server, endpoint, "create_evaluation", "As project owner, create a pair of trials from a source task's file and correction event. Both start from the same page, only one gets the correction.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			apigen.CreateWorkEvaluationRequest
		}) (apigen.WorkEvaluation, error) {
			return api.CreateWorkEvaluation(ctx, in.ProjectID, in.TaskID, in.CreateWorkEvaluationRequest)
		})
	boardTool(server, endpoint, "get_evaluation", "Inspect the original and corrected trial results, their output digests and trace task IDs.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			EvaluationID string `json:"evaluation_id"`
		}) (apigen.WorkEvaluation, error) {
			return api.GetWorkEvaluation(ctx, in.ProjectID, in.EvaluationID)
		})
	boardTool(server, endpoint, "list_task_resources", "List project resource ownership, current borrowers and cleanup results.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			apigen.ListWorkResourcesParams
		}) (apigen.WorkResources, error) {
			return api.ListWorkResources(ctx, in.ProjectID, &in.ListWorkResourcesParams)
		})
	boardTool(server, endpoint, "attach_task_resource", "As project owner, associate a container ID, browser session ID, postgres binding name or file (site version ID) with this task. Temporary runtimes stop after use.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			apigen.AttachWorkResourceRequest
		}) (apigen.WorkResource, error) {
			return api.AttachWorkResource(ctx, in.ProjectID, in.TaskID, in.AttachWorkResourceRequest)
		})
	boardTool(server, endpoint, "manage_task_resource", "As project owner, borrow, return, transfer, retain, inspect or release a task resource using the version read from the ledger.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			ResourceID string `json:"resource_id"`
			apigen.ManageWorkResourceRequest
		}) (apigen.WorkResource, error) {
			return api.ManageWorkResource(ctx, in.ProjectID, in.ResourceID, in.ManageWorkResourceRequest)
		})
	boardTool(server, endpoint, "list_checks", "Read the latest acceptance evidence per task, or history for one task. Nonempty changes mean the evidence needs revalidation.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			apigen.ListWorkChecksParams
		}) (apigen.WorkChecks, error) {
			return api.ListWorkChecks(ctx, in.ProjectID, &in.ListWorkChecksParams)
		})
	boardTool(server, endpoint, "check_site", "Record the actual Gateway home page status, expected text match and version of a published site in this project.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			SiteName        string `json:"site_name"`
			ExpectedText    string `json:"expected_text"`
			ExpectedVersion int    `json:"expected_version"`
		}) (apigen.WorkCheck, error) {
			return api.CheckWorkSite(ctx, in.ProjectID, in.TaskID, apigen.CheckWorkSiteRequest{
				SiteName: in.SiteName, ExpectedText: in.ExpectedText, ExpectedVersion: in.ExpectedVersion,
			})
		})
	boardTool(server, endpoint, "queue_run", "Queue a task you own for a named local executor. Use the current task version.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			apigen.QueueWorkRunRequest
		}) (apigen.WorkRun, error) {
			return api.QueueWorkRun(ctx, in.ProjectID, in.TaskID, in.QueueWorkRunRequest)
		})
	boardTool(server, endpoint, "list_runs", "Read attempts with source task titles and numbers. Filter by requested_by or active_only. Use get_task for checkpoints and decisions.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			apigen.ListWorkRunsParams
		}) (apigen.WorkRuns, error) {
			return api.ListWorkRuns(ctx, in.ProjectID, &in.ListWorkRunsParams)
		})
	boardTool(server, endpoint, "cancel_run", "Revoke execution rights and record why the run was stopped.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			RunID string `json:"run_id"`
			apigen.CancelWorkRunRequest
		}) (apigen.WorkRun, error) {
			return api.CancelWorkRun(ctx, in.ProjectID, in.RunID, in.CancelWorkRunRequest)
		})
	boardTool(server, endpoint, "list_tasks", "List project tasks. Filter by owner, status, tag, trial or q and page by before. Set plan_candidate to find tasks eligible for a new plan.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			apigen.ListWorkTasksParams
		}) (apigen.WorkTaskPage, error) {
			return api.ListWorkTasks(ctx, in.ProjectID, &in.ListWorkTasksParams)
		})
	boardTool(server, endpoint, "get_task", "Read the current step, checklist, dependencies, decisions, recent activity and permitted actions.",
		func(ctx context.Context, api *client.Client, in taskRef) (apigen.WorkTaskDetail, error) {
			return api.GetWorkTask(ctx, in.ProjectID, in.TaskID)
		})
	boardTool(server, endpoint, "create_task", "Create a task with a clear outcome in its description and a concrete next step.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			apigen.CreateWorkTaskRequest
		}) (apigen.WorkTask, error) {
			return api.CreateWorkTask(ctx, in.ProjectID, in.CreateWorkTaskRequest)
		})
	boardTool(server, endpoint, "update_task", "Change task details or ownership at the version read from get_task.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			apigen.UpdateWorkTaskRequest
		}) (apigen.WorkTask, error) {
			return api.UpdateWorkTask(ctx, in.ProjectID, in.TaskID, in.UpdateWorkTaskRequest)
		})
	boardTool(server, endpoint, "transition_task", "Use an available action from get_task with expected_version. Completing needs an outcome. Parking takes a reason or a return time.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			apigen.TransitionWorkTaskRequest
		}) (apigen.WorkTask, error) {
			return api.TransitionWorkTask(ctx, in.ProjectID, in.TaskID, in.TransitionWorkTaskRequest)
		})
	boardTool(server, endpoint, "list_task_activity", "Read earlier task events, newest first.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			apigen.ListWorkTaskActivityParams
		}) (apigen.WorkTaskActivityPage, error) {
			return api.ListWorkTaskActivity(ctx, in.ProjectID, in.TaskID, &in.ListWorkTaskActivityParams)
		})
	boardTool(server, endpoint, "add_task_activity", "Record a checkpoint or evidence on the task.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			apigen.AddWorkTaskActivityRequest
		}) (apigen.WorkTaskEvent, error) {
			return api.AddWorkTaskActivity(ctx, in.ProjectID, in.TaskID, in.AddWorkTaskActivityRequest)
		})
	boardTool(server, endpoint, "add_checklist_item", "Add an acceptance step to a task.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			apigen.AddWorkChecklistItemRequest
		}) (apigen.WorkChecklistItem, error) {
			return api.AddWorkChecklistItem(ctx, in.ProjectID, in.TaskID, in.AddWorkChecklistItemRequest)
		})
	boardTool(server, endpoint, "update_checklist_item", "Rename or mark a step complete after verification.",
		func(ctx context.Context, api *client.Client, in struct {
			checklistRef
			apigen.UpdateWorkChecklistItemRequest
		}) (apigen.WorkChecklistItem, error) {
			return api.UpdateWorkChecklistItem(ctx, in.ProjectID, in.TaskID, in.ItemID, in.UpdateWorkChecklistItemRequest)
		})
	boardTool(server, endpoint, "remove_checklist_item", "Remove a specific checklist item.",
		func(ctx context.Context, api *client.Client, in checklistRef) (workReceipt, error) {
			err := api.DeleteWorkChecklistItem(ctx, in.ProjectID, in.TaskID, in.ItemID)
			return workReceipt{Updated: err == nil}, err
		})
	boardTool(server, endpoint, "add_task_dependency", "Wait for the blocker task to finish.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			apigen.AddWorkDependencyRequest
		}) (apigen.WorkDependency, error) {
			return api.AddWorkTaskDependency(ctx, in.ProjectID, in.TaskID, in.AddWorkDependencyRequest)
		})
	boardTool(server, endpoint, "remove_task_dependency", "Remove a dependency and recheck whether the task is ready.",
		func(ctx context.Context, api *client.Client, in dependencyRef) (workReceipt, error) {
			err := api.RemoveWorkTaskDependency(ctx, in.ProjectID, in.TaskID, in.BlockerID)
			return workReceipt{Updated: err == nil}, err
		})
	boardTool(server, endpoint, "request_decision", "Send a decision, question, review, or fyi to a member. A blocking request pauses work.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			apigen.CreateWorkRequestRequest
		}) (apigen.WorkRequest, error) {
			return api.CreateWorkTaskRequest(ctx, in.ProjectID, in.TaskID, in.CreateWorkRequestRequest)
		})
	boardTool(server, endpoint, "list_inbox", "List the signed-in account’s open requests, assigned tasks and active goals.",
		func(ctx context.Context, api *client.Client, in struct{}) (apigen.WorkInbox, error) {
			return api.GetWorkInbox(ctx)
		})
	boardTool(server, endpoint, "answer_request", "Answer a request addressed to the signed-in account.",
		func(ctx context.Context, api *client.Client, in struct {
			requestRef
			apigen.AnswerWorkRequestRequest
		}) (apigen.WorkRequest, error) {
			return api.AnswerWorkRequest(ctx, in.ProjectID, in.RequestID, in.AnswerWorkRequestRequest)
		})
	boardTool(server, endpoint, "withdraw_request", "Withdraw an open request and record the reason.",
		func(ctx context.Context, api *client.Client, in struct {
			requestRef
			apigen.WithdrawWorkRequestRequest
		}) (apigen.WorkRequest, error) {
			return api.WithdrawWorkRequest(ctx, in.ProjectID, in.RequestID, in.WithdrawWorkRequestRequest)
		})
	boardTool(server, endpoint, "list_goals", "List project goals with verified progress counts.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			apigen.ListWorkGoalsParams
		}) (goalList, error) {
			goals, err := api.ListWorkGoals(ctx, in.ProjectID, &in.ListWorkGoalsParams)
			return goalList{Goals: goals}, err
		})
	boardTool(server, endpoint, "create_goal", "Set a measurable project goal.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			apigen.CreateWorkGoalRequest
		}) (apigen.WorkGoal, error) {
			return api.CreateWorkGoal(ctx, in.ProjectID, in.CreateWorkGoalRequest)
		})
	boardTool(server, endpoint, "get_goal", "Read a goal with linked tasks and review history.",
		func(ctx context.Context, api *client.Client, in goalRef) (apigen.WorkGoalDetail, error) {
			return api.GetWorkGoal(ctx, in.ProjectID, in.GoalID)
		})
	boardTool(server, endpoint, "update_goal", "Revise a goal at an expected version. Its owner can set review_plan (agent, minutes, optional next_at) or stop_reviews.",
		func(ctx context.Context, api *client.Client, in struct {
			goalRef
			apigen.UpdateWorkGoalRequest
		}) (apigen.WorkGoal, error) {
			return api.UpdateWorkGoal(ctx, in.ProjectID, in.GoalID, in.UpdateWorkGoalRequest)
		})
	boardTool(server, endpoint, "link_goal_task", "Link a task to a goal in the same project.",
		func(ctx context.Context, api *client.Client, in goalTaskRef) (workReceipt, error) {
			err := api.LinkWorkGoalTask(ctx, in.ProjectID, in.GoalID, in.TaskID)
			return workReceipt{Updated: err == nil}, err
		})
	boardTool(server, endpoint, "unlink_goal_task", "Remove a task from a goal.",
		func(ctx context.Context, api *client.Client, in goalTaskRef) (workReceipt, error) {
			err := api.UnlinkWorkGoalTask(ctx, in.ProjectID, in.GoalID, in.TaskID)
			return workReceipt{Updated: err == nil}, err
		})
	boardTool(server, endpoint, "record_goal_review", "Record an assessment of on_track, at_risk or off_track with evidence and a next action.",
		func(ctx context.Context, api *client.Client, in struct {
			goalRef
			apigen.CreateWorkGoalReviewRequest
		}) (apigen.WorkGoalReview, error) {
			return api.CreateWorkGoalReview(ctx, in.ProjectID, in.GoalID, in.CreateWorkGoalReviewRequest)
		})
	boardTool(server, endpoint, "pin_task_knowledge", "Pin one reviewed knowledge version to a task. Read the task and entry versions before pinning.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			apigen.PinWorkKnowledgeRequest
		}) (apigen.WorkKnowledgeReference, error) {
			return api.PinWorkKnowledge(ctx, in.ProjectID, in.TaskID, in.PinWorkKnowledgeRequest)
		})
	boardTool(server, endpoint, "unpin_task_knowledge", "Remove a knowledge reference from this task using its reference ID and the current task version.",
		func(ctx context.Context, api *client.Client, in struct {
			taskRef
			ReferenceID     string `json:"reference_id"`
			ExpectedVersion int    `json:"expected_version"`
		}) (workReceipt, error) {
			err := api.UnpinWorkKnowledge(ctx, in.ProjectID, in.TaskID, in.ReferenceID, in.ExpectedVersion)
			return workReceipt{Updated: err == nil}, err
		})
	boardTool(server, endpoint, "list_knowledge", "Find project knowledge by q or tag.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			apigen.ListWorkKnowledgeParams
		}) (apigen.WorkKnowledgePage, error) {
			return api.ListWorkKnowledge(ctx, in.ProjectID, &in.ListWorkKnowledgeParams)
		})
	boardTool(server, endpoint, "create_knowledge", "Save a reusable finding and its source task.",
		func(ctx context.Context, api *client.Client, in struct {
			projectInput
			apigen.CreateWorkKnowledgeRequest
		}) (apigen.WorkKnowledgeEntry, error) {
			return api.CreateWorkKnowledge(ctx, in.ProjectID, in.CreateWorkKnowledgeRequest)
		})
	boardTool(server, endpoint, "get_knowledge", "Read a project knowledge entry.",
		func(ctx context.Context, api *client.Client, in entryRef) (apigen.WorkKnowledgeEntry, error) {
			return api.GetWorkKnowledge(ctx, in.ProjectID, in.EntryID)
		})
	boardTool(server, endpoint, "update_knowledge", "Revise or archive a knowledge entry at its current version.",
		func(ctx context.Context, api *client.Client, in struct {
			entryRef
			apigen.UpdateWorkKnowledgeRequest
		}) (apigen.WorkKnowledgeEntry, error) {
			return api.UpdateWorkKnowledge(ctx, in.ProjectID, in.EntryID, in.UpdateWorkKnowledgeRequest)
		})
}
