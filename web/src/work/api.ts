import { client } from '../client';
import type { components, operations } from '../api.gen';

export type Schema = components['schemas'];
export type Task = Schema['WorkTask'];
export type Detail = Schema['WorkTaskDetail'];
export type Run = Schema['WorkRun'];
export type Plan = Schema['WorkPlan'];
export type PlanNode = Schema['WorkPlanNode'];
export type PlanDetail = Schema['WorkPlanDetail'];
export type Activity = Schema['WorkTaskEvent'];
export type Request = Schema['WorkRequest'];
export type Goal = Schema['WorkGoal'];
export type Entry = Schema['WorkKnowledgeEntry'];
export type Check = Schema['WorkCheck'];

type Reply<T> = { data?: T; error?: Schema['Error']; response: Response };

export class WorkAPIError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.status = status;
  }
}

async function data<T>(pending: Promise<Reply<T>>): Promise<T> {
  const { data, error, response } = await pending;
  if (error) throw new WorkAPIError(error.message, response.status);
  if (!response.ok || data === undefined)
    throw new Error(`未收到请求结果，HTTP ${response.status}`);
  return data;
}

async function empty(pending: Promise<Reply<unknown>>) {
  const { error, response } = await pending;
  if (error) throw new Error(error.message);
  if (response.status !== 204)
    throw new Error(`操作未完成，HTTP ${response.status}`);
}

export const inbox = () => data(client.GET('/api/v1/inbox'));
export const inboxHistory = (before?: string) =>
  data(client.GET('/api/v1/inbox/history', { params: { query: { before } } }));
export const watches = (before?: string) =>
  data(client.GET('/api/v1/inbox/watches', { params: { query: { before } } }));
export const watchedUpdates = (before?: number, unreadOnly?: boolean) =>
  data(
    client.GET('/api/v1/inbox/updates', {
      params: { query: { before, unread_only: unreadOnly } },
    }),
  );
export const changeWatch = (
  projectID: string,
  taskID: string,
  body: Schema['ChangeWorkWatchRequest'],
) =>
  data(
    client.POST('/api/v1/projects/{projectID}/tasks/{taskID}/watch', {
      params: { path: { projectID, taskID } },
      body,
    }),
  );

export function boardAPI(projectID: string) {
  return {
    workspace: (taskID: string) =>
      data(
        client.GET('/api/v1/projects/{projectID}/tasks/{taskID}/workspace', {
          params: { path: { projectID, taskID } },
        }),
      ),
    files: (taskID: string, recordID: string) =>
      data(
        client.GET(
          '/api/v1/projects/{projectID}/tasks/{taskID}/workspace/{recordID}',
          { params: { path: { projectID, taskID, recordID } } },
        ),
      ),
    capture: (taskID: string, recordID: string, vote: boolean) =>
      data(
        client.POST(
          '/api/v1/projects/{projectID}/tasks/{taskID}/workspace/{recordID}',
          { params: { path: { projectID, taskID, recordID } }, body: { vote } },
        ),
      ),
    votes: (taskID: string, recordID: string) =>
      data(
        client.GET(
          '/api/v1/projects/{projectID}/tasks/{taskID}/workspace/{recordID}/vote',
          { params: { path: { projectID, taskID, recordID } } },
        ),
      ),
    vote: (taskID: string, recordID: string) =>
      data(
        client.POST(
          '/api/v1/projects/{projectID}/tasks/{taskID}/workspace/{recordID}/vote',
          { params: { path: { projectID, taskID, recordID } } },
        ),
      ),
    plans: (before?: string) =>
      data(
        client.GET('/api/v1/projects/{projectID}/plans', {
          params: { path: { projectID }, query: { before } },
        }),
      ),
    plan: (planID: string) =>
      data(
        client.GET('/api/v1/projects/{projectID}/plans/{planID}', {
          params: { path: { projectID, planID } },
        }),
      ),
    createPlan: (body: Schema['CreateWorkPlanRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/plans', {
          params: { path: { projectID } },
          body,
        }),
      ),
    updatePlan: (planID: string, body: Schema['UpdateWorkPlanRequest']) =>
      data(
        client.PATCH('/api/v1/projects/{projectID}/plans/{planID}', {
          params: { path: { projectID, planID } },
          body,
        }),
      ),
    executors: () =>
      data(
        client.GET('/api/v1/projects/{projectID}/executors', {
          params: { path: { projectID } },
        }),
      ),
    evaluations: (taskID: string) =>
      data(
        client.GET('/api/v1/projects/{projectID}/tasks/{taskID}/evaluations', {
          params: { path: { projectID, taskID } },
        }),
      ),
    evaluate: (taskID: string, body: Schema['CreateWorkEvaluationRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/tasks/{taskID}/evaluations', {
          params: { path: { projectID, taskID } },
          body,
        }),
      ),
    resources: (taskID: string) =>
      data(
        client.GET('/api/v1/projects/{projectID}/task-resources', {
          params: { path: { projectID }, query: { task_id: taskID } },
        }),
      ),
    attach: (taskID: string, body: Schema['AttachWorkResourceRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/tasks/{taskID}/resources', {
          params: { path: { projectID, taskID } },
          body,
        }),
      ),
    manage: (resourceID: string, body: Schema['ManageWorkResourceRequest']) =>
      data(
        client.POST(
          '/api/v1/projects/{projectID}/task-resources/{resourceID}/actions',
          { params: { path: { projectID, resourceID } }, body },
        ),
      ),
    tasks: (query?: operations['listWorkTasks']['parameters']['query']) =>
      data(
        client.GET('/api/v1/projects/{projectID}/tasks', {
          params: { path: { projectID }, query },
        }),
      ),
    task: (taskID: string) =>
      data(
        client.GET('/api/v1/projects/{projectID}/tasks/{taskID}', {
          params: { path: { projectID, taskID } },
        }),
      ),
    watch: (taskID: string) =>
      data(
        client.GET('/api/v1/projects/{projectID}/tasks/{taskID}/watch', {
          params: { path: { projectID, taskID } },
        }),
      ),
    projectActivity: (before?: number, decisionsOnly?: boolean) =>
      data(
        client.GET('/api/v1/projects/{projectID}/activity', {
          params: {
            path: { projectID },
            query: { before, decisions_only: decisionsOnly },
          },
        }),
      ),
    activity: (
      taskID: string,
      query?: operations['listWorkTaskActivity']['parameters']['query'],
    ) =>
      data(
        client.GET('/api/v1/projects/{projectID}/tasks/{taskID}/activity', {
          params: { path: { projectID, taskID }, query },
        }),
      ),
    create: (body: Schema['CreateWorkTaskRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/tasks', {
          params: { path: { projectID } },
          body,
        }),
      ),
    edit: (taskID: string, body: Schema['UpdateWorkTaskRequest']) =>
      data(
        client.PATCH('/api/v1/projects/{projectID}/tasks/{taskID}', {
          params: { path: { projectID, taskID } },
          body,
        }),
      ),
    transition: (taskID: string, body: Schema['TransitionWorkTaskRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/tasks/{taskID}/transitions', {
          params: { path: { projectID, taskID } },
          body,
        }),
      ),
    log: (taskID: string, body: Schema['AddWorkTaskActivityRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/tasks/{taskID}/activity', {
          params: { path: { projectID, taskID } },
          body,
        }),
      ),
    addStep: (taskID: string, body: Schema['AddWorkChecklistItemRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/tasks/{taskID}/checklist', {
          params: { path: { projectID, taskID } },
          body,
        }),
      ),
    step: (
      taskID: string,
      itemID: string,
      body: Schema['UpdateWorkChecklistItemRequest'],
    ) =>
      data(
        client.PATCH(
          '/api/v1/projects/{projectID}/tasks/{taskID}/checklist/{itemID}',
          { params: { path: { projectID, taskID, itemID } }, body },
        ),
      ),
    removeStep: (taskID: string, itemID: string) =>
      empty(
        client.DELETE(
          '/api/v1/projects/{projectID}/tasks/{taskID}/checklist/{itemID}',
          { params: { path: { projectID, taskID, itemID } } },
        ),
      ),
    depend: (taskID: string, body: Schema['AddWorkDependencyRequest']) =>
      data(
        client.POST(
          '/api/v1/projects/{projectID}/tasks/{taskID}/dependencies',
          { params: { path: { projectID, taskID } }, body },
        ),
      ),
    removeDependency: (taskID: string, blockerID: string) =>
      empty(
        client.DELETE(
          '/api/v1/projects/{projectID}/tasks/{taskID}/dependencies/{blockerID}',
          { params: { path: { projectID, taskID, blockerID } } },
        ),
      ),
    ask: (taskID: string, body: Schema['CreateWorkRequestRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/tasks/{taskID}/requests', {
          params: { path: { projectID, taskID } },
          body,
        }),
      ),
    answer: (requestID: string, body: Schema['AnswerWorkRequestRequest']) =>
      data(
        client.POST(
          '/api/v1/projects/{projectID}/requests/{requestID}/answer',
          { params: { path: { projectID, requestID } }, body },
        ),
      ),
    withdraw: (requestID: string, body: Schema['WithdrawWorkRequestRequest']) =>
      data(
        client.POST(
          '/api/v1/projects/{projectID}/requests/{requestID}/withdraw',
          { params: { path: { projectID, requestID } }, body },
        ),
      ),
    queue: (taskID: string, body: Schema['QueueWorkRunRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/tasks/{taskID}/runs', {
          params: { path: { projectID, taskID } },
          body,
        }),
      ),
    cancel: (runID: string, body: Schema['CancelWorkRunRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/runs/{runID}/cancel', {
          params: { path: { projectID, runID } },
          body,
        }),
      ),
    runs: (query?: operations['listWorkRuns']['parameters']['query']) =>
      data(
        client.GET('/api/v1/projects/{projectID}/runs', {
          params: { path: { projectID }, query },
        }),
      ),
    checks: (query?: operations['listWorkChecks']['parameters']['query']) =>
      data(
        client.GET('/api/v1/projects/{projectID}/checks', {
          params: { path: { projectID }, query },
        }),
      ),
    check: (taskID: string, body: Schema['CheckWorkSiteRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/tasks/{taskID}/checks', {
          params: { path: { projectID, taskID } },
          body,
        }),
      ),
    goals: (query?: operations['listWorkGoals']['parameters']['query']) =>
      data(
        client.GET('/api/v1/projects/{projectID}/goals', {
          params: { path: { projectID }, query },
        }),
      ),
    goal: (goalID: string) =>
      data(
        client.GET('/api/v1/projects/{projectID}/goals/{goalID}', {
          params: { path: { projectID, goalID } },
        }),
      ),
    createGoal: (body: Schema['CreateWorkGoalRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/goals', {
          params: { path: { projectID } },
          body,
        }),
      ),
    editGoal: (goalID: string, body: Schema['UpdateWorkGoalRequest']) =>
      data(
        client.PATCH('/api/v1/projects/{projectID}/goals/{goalID}', {
          params: { path: { projectID, goalID } },
          body,
        }),
      ),
    review: (goalID: string, body: Schema['CreateWorkGoalReviewRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/goals/{goalID}/reviews', {
          params: { path: { projectID, goalID } },
          body,
        }),
      ),
    link: (goalID: string, body: Schema['LinkWorkGoalTaskRequest']) =>
      empty(
        client.POST('/api/v1/projects/{projectID}/goals/{goalID}/tasks', {
          params: { path: { projectID, goalID } },
          body,
        }),
      ),
    unlink: (goalID: string, taskID: string) =>
      empty(
        client.DELETE(
          '/api/v1/projects/{projectID}/goals/{goalID}/tasks/{taskID}',
          { params: { path: { projectID, goalID, taskID } } },
        ),
      ),
    pinKnowledge: (taskID: string, body: Schema['PinWorkKnowledgeRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/tasks/{taskID}/knowledge', {
          params: { path: { projectID, taskID } },
          body,
        }),
      ),
    unpinKnowledge: (taskID: string, referenceID: string, version: number) =>
      empty(
        client.DELETE(
          '/api/v1/projects/{projectID}/tasks/{taskID}/knowledge/{referenceID}',
          {
            params: {
              path: { projectID, taskID, referenceID },
              query: { expected_version: version },
            },
          },
        ),
      ),
    knowledge: (
      query?: operations['listWorkKnowledge']['parameters']['query'],
    ) =>
      data(
        client.GET('/api/v1/projects/{projectID}/knowledge', {
          params: { path: { projectID }, query },
        }),
      ),
    entry: (entryID: string) =>
      data(
        client.GET('/api/v1/projects/{projectID}/knowledge/{entryID}', {
          params: { path: { projectID, entryID } },
        }),
      ),
    createEntry: (body: Schema['CreateWorkKnowledgeRequest']) =>
      data(
        client.POST('/api/v1/projects/{projectID}/knowledge', {
          params: { path: { projectID } },
          body,
        }),
      ),
    editEntry: (entryID: string, body: Schema['UpdateWorkKnowledgeRequest']) =>
      data(
        client.PATCH('/api/v1/projects/{projectID}/knowledge/{entryID}', {
          params: { path: { projectID, entryID } },
          body,
        }),
      ),
  };
}
