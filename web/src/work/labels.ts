import type { Activity, Check, Run, Schema, Task } from './api';

export const statusText: Record<Task['status'], string> = {
  ready: '待处理',
  in_progress: '进行中',
  waiting: '等待中',
  human_review: '待答复',
  parked: '已暂缓',
  done: '已完成',
  closed: '已关闭',
};
export const priorityText: Record<Task['priority'], string> = {
  high: '高',
  normal: '普通',
  low: '低',
};
export const runText: Record<Run['state'], string> = {
  queued: '排队中',
  running: '执行中',
  interrupted: '已中断',
  waiting: '请求决策',
  failed: '未通过',
  succeeded: '已通过',
  cancelled: '已取消',
};
export function taskSection(hash: string, trial: boolean) {
  if (hash === '#resources') return 'resources';
  if (trial) return 'activity';
  if (hash === '#evidence' || hash.startsWith('#evaluation-'))
    return 'evidence';
  if (hash === '#requests') return 'requests';
  if (hash === '#steps') return 'steps';
  return 'activity';
}

export function agentLabel(agent: string) {
  if (!agent.startsWith('evaluation-')) return agent;
  if (agent.endsWith('-baseline')) return '原始组';
  if (agent.endsWith('-corrected')) return '纠正组';
  return agent;
}
export const actionText: Record<Schema['WorkTaskAction'], string> = {
  accept_card: '认领任务',
  start: '手动开始',
  progress: '记录进展',
  wait: '等待外部条件',
  resume: '恢复执行',
  submit_review: '提交评审',
  complete: '完成任务',
  park: '暂缓任务',
  unpark: '结束暂缓',
  close: '关闭任务',
  reopen: '重新打开',
};
export const kindText: Record<Schema['WorkRequestKind'], string> = {
  question: '问题',
  decision: '决策',
  review: '评审',
  fyi: '通知',
};
export const goalText: Record<Schema['WorkGoalStatus'], string> = {
  active: '进行中',
  paused: '已暂停',
  achieved: '已达成',
  closed: '已关闭',
};
export const reviewText: Record<Schema['WorkGoalAssessment'], string> = {
  on_track: '进展正常',
  at_risk: '存在风险',
  off_track: '偏离目标',
};

export function options<T extends string>(labels: Record<T, string>) {
  return (Object.keys(labels) as T[]).map((value) => ({
    value,
    label: labels[value],
  }));
}
export const clock = (iso: string) =>
  new Date(iso).toLocaleTimeString('zh-CN', {
    hour12: false,
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
export const date = (iso: string) =>
  new Date(iso).toLocaleString('zh-CN', {
    month: 'numeric',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
export function timeSpan(ms: number) {
  if (ms > 0 && ms < 1000) return '不足 1 秒';
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return s + ' 秒';
  if (s < 3600)
    return Math.floor(s / 60) + ' 分' + (s % 60 ? ' ' + (s % 60) + ' 秒' : '');
  return (
    Math.floor(s / 3600) +
    ' 小时' +
    (Math.floor((s % 3600) / 60)
      ? ' ' + Math.floor((s % 3600) / 60) + ' 分'
      : '')
  );
}
export function checkText(check: Pick<Check, 'passed' | 'changes'>) {
  return check.changes.length
    ? '需要重验'
    : check.passed
      ? '验收通过'
      : '验收未通过';
}
export function taskContext(task: Task) {
  if (task.status === 'done') return task.outcome;
  if (task.status === 'closed') return task.closed_reason;
  if (task.status === 'parked' && task.parked_until)
    return date(task.parked_until) + ' 恢复';
  return task.waiting_reason || task.next_step || task.description;
}
export const activeRun = (runs: Run[]) =>
  runs.find((r) => r.state === 'queued' || r.state === 'running');
type Interval = Pick<Run, 'attempt' | 'started_at' | 'finished_at' | 'state'>;
export const runTime = (run: Interval, now: number) =>
  run.started_at
    ? Math.max(
        0,
        (run.finished_at ? Date.parse(run.finished_at) : now) -
          Date.parse(run.started_at),
      )
    : 0;
export function trace<T extends Interval>(runs: T[], now: number) {
  const observed = runs
    .filter((r) => r.started_at)
    .toSorted((a, b) => a.attempt - b.attempt);
  if (!observed.length) return null;
  const start = Date.parse(observed[0].started_at!);
  const end = runs.some((run) => run.state === 'queued')
    ? undefined
    : observed.at(-1)?.finished_at;
  const total = Math.max(1, (end ? Date.parse(end) : now) - start);
  const active = observed.reduce((sum, r) => sum + runTime(r, now), 0);
  return {
    total,
    active,
    idle: Math.max(0, total - active),
    segments: observed.map((r) => ({
      run: r,
      left: (100 * (Date.parse(r.started_at!) - start)) / total,
      width: (100 * runTime(r, now)) / total,
    })),
  };
}
export function groupActivity<T extends Pick<Activity, 'kind' | 'run_id'>>(
  events: T[],
) {
  const groups: T[][] = [];
  for (const e of events) {
    const last = groups.at(-1);
    if (
      e.kind === 'tool' &&
      last?.[0].kind === 'tool' &&
      last[0].run_id === e.run_id
    )
      last.push(e);
    else groups.push([e]);
  }
  return groups;
}

export function reviewResult(
  status: Task['status'],
  run?: Pick<Run, 'state' | 'summary'>,
  pending?: Pick<Schema['WorkRequest'], 'kind' | 'title'>,
) {
  if (status === 'human_review' && pending) {
    return {
      state: 'waiting',
      label: pending.kind === 'decision' ? '等待决策' : statusText[status],
      reason: pending.title,
    };
  }
  if (
    status === 'ready' &&
    run &&
    ['failed', 'interrupted', 'cancelled', 'queued'].includes(run.state)
  ) {
    return {
      state: run.state,
      label: run.state === 'failed' ? '复查失败' : runText[run.state],
      reason: run.state === 'queued' ? undefined : run.summary,
    };
  }
  return { label: statusText[status] };
}
