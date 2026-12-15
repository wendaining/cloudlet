import type { components } from '../api.gen';
import { client } from '../client';

export type Worker = components['schemas']['WorkerResourceStatus'];
export type Container = components['schemas']['ContainerResourceStatus'];
export type Resource = Worker | Container;
export async function getResources(projectID: string) {
  const { data, error, response } = await client.GET(
    '/api/v1/projects/{projectID}/resources',
    { params: { path: { projectID } } },
  );
  if (error) throw new Error(error.message);
  if (!data || data.project_id !== projectID)
    throw new Error(`无法核对项目资源，HTTP ${response.status}`);
  return data;
}

export const isWorker = (r: Resource): r is Worker =>
  'latest_deployment_id' in r;
export const activeID = (r: Resource) =>
  isWorker(r) ? r.active_deployment_id : r.active_execution_id;
export const address = (r: Resource) =>
  isWorker(r) ? r.hostname : r.hostname + r.path_prefix;

export function imageName(image: string, digest: string) {
  const suffix = '@' + digest;
  return digest && image.endsWith(suffix)
    ? image.slice(0, -suffix.length)
    : image;
}
export const stateLabel: Record<string, string> = {
  active: '提供服务',
  pending: '准备中',
  ready: '已就绪',
  retired: '已退役',
  stopped: '已停止',
  failed: '失败',
  absent: '无容器',
  created: '已创建',
  running: '运行中',
  paused: '已暂停',
  restarting: '重启中',
  removing: '移除中',
  exited: '已退出',
  dead: '异常终止',
  mixed: '部分异常',
  draining: '等待请求结束',
};
export const operationLabel: Record<string, string> = {
  'worker.deploy': '发布版本',
  'worker.activate': '激活版本',
  'worker.stop': '停止部署',
  'worker.restore': '恢复版本',
  'worker.scale': '调整副本',
  'container.create': '创建容器',
  'container.stop': '停止容器',
  'container.restart': '重新启动',
  'container.update': '更新配置',
  'container.recover': '恢复容器',
  'container.delete': '删除容器',
};
export function attention(
  desired: string,
  actual: string,
  counts?: { running: number; desired: number },
) {
  if (desired === 'failed') return '交付失败';
  if (desired === 'active') {
    if (actual !== 'running') return '运行状态异常';
    if (counts && counts.running !== counts.desired) return '副本数不符';
  }
  if (
    ['retired', 'stopped'].includes(desired) &&
    !['absent', 'exited', 'dead'].includes(actual)
  )
    return '仍有执行占用资源';
  return '';
}
export const warning = (r: Resource) =>
  attention(
    r.desired_state,
    r.actual_state,
    isWorker(r)
      ? { running: r.running_replicas, desired: r.desired_replicas }
      : undefined,
  );
