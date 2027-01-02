import type { Plan, PlanNode, Schema, Task } from './api';
import { runText, statusText, taskContext } from './labels';

export const planState: Record<Plan['state'], string> = {
  running: '调度中',
  paused: '已暂停',
  stopped: '已停止',
};

export const lanes = {
  attention: '需要处理',
  running: '执行中',
  queue: '等待与排队',
  done: '已完成',
};

export function executor({ run, agent }: PlanNode) {
  return run && run.state !== 'queued' ? run.agent : agent;
}

export function planColumns(
  nodes: PlanNode[],
  agents: string[],
  byAgent: boolean,
) {
  const labels = byAgent
    ? [
        ['', '共享领取'],
        ...(nodes.some((n) => n.assignee_id && !executor(n))
          ? [['待选择执行端', '待选择执行端']]
          : []),
        ...Array.from(
          new Set([...agents, ...nodes.map(executor).filter(Boolean)]),
        ).map((name) => [name, name]),
      ]
    : Object.entries(lanes);
  const groups = new Map<string, PlanNode[]>();
  for (const node of nodes) {
    const key = byAgent
      ? executor(node) || (node.assignee_id ? '待选择执行端' : '')
      : nodeState(node).lane;
    const group = groups.get(key) ?? [];
    group.push(node);
    groups.set(key, group);
  }
  return labels
    .filter(([key]) => key || groups.has(''))
    .map(([key, label]) => ({ key, label, items: groups.get(key) ?? [] }));
}

export function nodeState({
  task,
  run,
  requests,
  blockers,
  assignee_id,
  accepted_at,
}: PlanNode) {
  if (assignee_id && !accepted_at && !['done', 'closed'].includes(task.status))
    return {
      lane: 'attention',
      label: '待认领',
      note: '由指定成员选择手动处理或交给自己的 Agent',
    };
  if (assignee_id && accepted_at && !run && task.status === 'ready')
    return {
      lane: 'attention',
      label: '已认领',
      note: '请在卡片详情中选择执行方式',
    };
  if (task.status === 'done')
    return { lane: 'done', label: '已完成', note: task.outcome };
  if (task.status === 'closed')
    return { lane: 'attention', label: '已关闭', note: task.closed_reason };
  if (requests.length) {
    const first = requests[0];
    return {
      lane: 'attention',
      label: first.review_run_id ? '待验收' : '待答复',
      note: first.review_run_id ? first.body : first.title,
    };
  }
  if (task.status === 'in_progress')
    return {
      lane: 'running',
      label: '执行中',
      note: run?.state === 'running' ? run.summary : taskContext(task),
    };
  if (run && ['failed', 'cancelled', 'interrupted'].includes(run.state)) {
    return { lane: 'attention', label: runText[run.state], note: run.summary };
  }
  if (task.waiting_reason || task.status === 'parked') {
    return {
      lane: 'attention',
      label: statusText[task.status],
      note: taskContext(task),
    };
  }
  if (task.status === 'waiting') {
    const closed = blockers.some((d) => d.status === 'closed');
    return {
      lane: closed ? 'attention' : 'queue',
      label: closed ? '前置已关闭' : '等待前置',
      note: '',
    };
  }
  if (run?.state === 'queued')
    return { lane: 'queue', label: '排队中', note: taskContext(task) };
  return {
    lane: 'attention',
    label: statusText[task.status],
    note: taskContext(task),
  };
}

export type DraftTask = {
  id: number;
  key: string;
  title: string;
  description: string;
  priority: Task['priority'];
  source?: Task;
  agent?: string;
  assignee_id?: string;
  review: boolean;
  dependencies: number[];
};

export const executorPattern =
  /^(?!evaluation-)[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/;

export function unavailableBlockers(tasks: DraftTask[], id: number) {
  const dependents = new Map<number, number[]>();
  for (const item of tasks) {
    for (const parent of item.dependencies) {
      const children = dependents.get(parent) ?? [];
      children.push(item.id);
      dependents.set(parent, children);
    }
  }
  const excluded = new Set([id]);
  for (const key of excluded) {
    for (const child of dependents.get(key) ?? []) excluded.add(child);
  }
  return excluded;
}

export function planInputs(tasks: DraftTask[]): Schema['WorkPlanTaskInput'][] {
  if (!tasks.length || tasks.length > 200)
    throw new Error('请选择 1 至 200 项任务');
  const keys = new Map(tasks.map((t) => [t.id, t.key]));
  if (new Set(keys.values()).size !== tasks.length)
    throw new Error('每个任务标识只能使用一次');
  return tasks.map((task) => {
    if (task.assignee_id && task.agent)
      throw new Error('分派给成员的卡片由本人选择执行端');
    if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/.test(task.key))
      throw new Error('请检查「' + task.title + '」的任务标识');
    if (!task.title.trim() || Array.from(task.title.trim()).length > 200)
      throw new Error('请将 ' + task.key + ' 的标题长度控制在 1 至 200 个字符');
    return {
      key: task.key,
      agent: task.agent,
      assignee_id: task.assignee_id,
      review: task.review,
      depends_on: task.dependencies.map((id) => {
        const key = keys.get(id);
        if (!key) throw new Error('前置任务已经移除');
        return key;
      }),
      ...(task.source
        ? { task_id: task.source.id, expected_version: task.source.version }
        : {
            title: task.title.trim(),
            description: task.description.trim(),
            priority: task.priority,
          }),
    };
  });
}
