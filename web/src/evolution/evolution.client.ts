import createClient from 'openapi-fetch';
import type { components, paths } from '../api.gen';

export type EvolutionRunSummary = components['schemas']['EvolutionRunSummary'];
export type EvolutionRunDetail = components['schemas']['EvolutionRunDetail'];
export type EvolutionStage = components['schemas']['EvolutionStage'];
export type EvolutionCommit = components['schemas']['EvolutionCommit'];
export type EvolutionCheckout = components['schemas']['EvolutionCheckout'];
export type EvolutionVerification =
  components['schemas']['EvolutionVerification'];
export type CreateEvolutionRunRequest =
  components['schemas']['CreateEvolutionRunRequest'];
export type EvolutionCleanupResult =
  components['schemas']['EvolutionCleanupResult'];

const client = createClient<paths>();

export async function listEvolutionRuns(projectID: string) {
  const { data, error, response } = await client.GET(
    '/api/v1/projects/{projectID}/evolutions',
    {
      params: { path: { projectID } },
    },
  );
  const status = response.status;
  if (error) throw new Error(error.message);
  if (!data) throw new Error(`功能演化任务列表查询失败，状态码 ${status}`);
  return data;
}

export async function createEvolutionRun(
  projectID: string,
  body: CreateEvolutionRunRequest,
) {
  const { data, error, response } = await client.POST(
    '/api/v1/projects/{projectID}/evolutions',
    {
      params: { path: { projectID } },
      body,
    },
  );
  const status = response.status;
  if (error) throw new Error(error.message);
  if (!data) throw new Error(`创建功能演化任务失败，状态码 ${status}`);
  return data;
}

export async function getEvolutionRun(projectID: string, runID: string) {
  const { data, error, response } = await client.GET(
    '/api/v1/projects/{projectID}/evolutions/{runID}',
    {
      params: { path: { projectID, runID } },
    },
  );
  const status = response.status;
  if (error) throw new Error(error.message);
  if (!data) throw new Error(`功能演化详情查询失败，状态码 ${status}`);
  return data;
}

export async function cleanupEvolutionCheckouts(
  projectID: string,
  runID: string,
) {
  const { data, error, response } = await client.POST(
    '/api/v1/projects/{projectID}/evolutions/{runID}/cleanup',
    {
      params: { path: { projectID, runID } },
    },
  );
  const status = response.status;
  if (error) throw new Error(error.message);
  if (!data) throw new Error(`清理临时检出失败，状态码 ${status}`);
  return data;
}

export async function deleteEvolutionRun(projectID: string, runID: string) {
  const { error, response } = await client.DELETE(
    '/api/v1/projects/{projectID}/evolutions/{runID}',
    {
      params: { path: { projectID, runID } },
    },
  );
  const status = response.status;
  if (error) throw new Error(error.message);
  if (!response.ok) throw new Error(`删除功能演化任务失败，状态码 ${status}`);
}
