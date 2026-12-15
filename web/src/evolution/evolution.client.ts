import { client } from '../client';
import type { components } from '../api.gen';

export type EvolutionRunSummary = components['schemas']['EvolutionRunSummary'];
export type EvolutionRunDetail = components['schemas']['EvolutionRunDetail'];
export type EvolutionStage = components['schemas']['EvolutionStage'];
export type EvolutionCommit = components['schemas']['EvolutionCommit'];
export type CreateEvolutionRunRequest =
  components['schemas']['CreateEvolutionRunRequest'];

export async function listEvolutionRuns(projectID: string) {
  const { data, error, response } = await client.GET(
    '/api/v1/projects/{projectID}/evolutions',
    { params: { path: { projectID } } },
  );
  const status = response.status;
  if (error) throw new Error(error.message);
  if (!data || data.some((r) => r.project_id !== projectID))
    throw new Error(`无法读取项目的分析记录，HTTP ${status}`);
  return data;
}

export async function createEvolutionRun(
  projectID: string,
  body: CreateEvolutionRunRequest,
) {
  const { data, error, response } = await client.POST(
    '/api/v1/projects/{projectID}/evolutions',
    { params: { path: { projectID } }, body },
  );
  const status = response.status;
  if (error) throw new Error(error.message);
  if (!data || data.project_id !== projectID)
    throw new Error(`无法创建分析记录，HTTP ${status}`);
  return data;
}

export async function getEvolutionRun(projectID: string, runID: string) {
  const { data, error, response } = await client.GET(
    '/api/v1/projects/{projectID}/evolutions/{runID}',
    { params: { path: { projectID, runID } } },
  );
  const status = response.status;
  if (error) throw new Error(error.message);
  if (!data || data.run.project_id !== projectID || data.run.id !== runID)
    throw new Error(`无法读取分析详情，HTTP ${status}`);
  return data;
}

export async function cleanupEvolutionCheckouts(
  projectID: string,
  runID: string,
) {
  const { data, error, response } = await client.POST(
    '/api/v1/projects/{projectID}/evolutions/{runID}/actions',
    {
      params: { path: { projectID, runID } },
      body: { action: 'cleanup' },
    },
  );
  const status = response.status;
  if (error) throw new Error(error.message);
  if (data?.action !== 'cleanup' || data.cleaned_count === undefined)
    throw new Error(`无法确认清理结果，HTTP ${status}`);
  return data.cleaned_count;
}
