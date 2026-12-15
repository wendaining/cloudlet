import { it, expect } from 'vitest';
import {
  agentLabel,
  taskSection,
  checkText,
  groupActivity,
  reviewResult,
  timeSpan,
  trace,
} from './labels';

it('任务链接在当前地址选择页签，评测任务只开放活动和资源', () => {
  for (const section of ['steps', 'requests', 'evidence', 'resources']) {
    expect(taskSection('#' + section, false)).toBe(section);
    expect(taskSection('#' + section, true)).toBe(
      section === 'resources' ? 'resources' : 'activity',
    );
  }
  expect(taskSection('#evaluation-1', false)).toBe('evidence');
  expect(taskSection('#evaluation-1', true)).toBe('activity');
  expect(taskSection('#unknown', false)).toBe('activity');
  expect(taskSection('', false)).toBe('activity');
});

it('区分评测组与普通执行端名称', () => {
  expect(agentLabel('evaluation-123-baseline')).toBe('原始组');
  expect(agentLabel('evaluation-123-corrected')).toBe('纠正组');
  expect(agentLabel('docs-baseline')).toBe('docs-baseline');
  expect(agentLabel('codex')).toBe('codex');
});

it('按实际时间排序，执行段和等待段共同覆盖整段时间', () => {
  const t = Date.UTC(2026, 11, 15, 8);
  const at = (n: number) => new Date(t + n * 1000).toISOString();
  const first = {
    state: 'interrupted' as const,
    attempt: 1,
    started_at: at(0),
    finished_at: at(15),
  };
  const second = { state: 'running' as const, attempt: 2, started_at: at(30) };
  const values = [second, first];
  const view = trace(values, t + 60000);
  expect(view?.active).toBe(45000);
  expect(view?.idle).toBe(15000);
  expect(view?.segments.map((x) => [x.left, x.width])).toEqual([
    [0, 25],
    [50, 50],
  ]);
  expect(values[0]).toBe(second);
  expect(trace([{ state: 'queued', attempt: 1 }], t)).toBeNull();
  expect(trace([first, { state: 'queued', attempt: 2 }], t + 60000)?.idle).toBe(
    45000,
  );
  expect(timeSpan(0)).toBe('0 秒');
  expect(timeSpan(327)).toBe('不足 1 秒');
  expect(timeSpan(1000)).toBe('1 秒');
  expect(timeSpan(3599000)).toBe('59 分 59 秒');
  expect(timeSpan(3600000)).toBe('1 小时');
});

it('只合并同次执行的相邻工具事件', () => {
  const groups = groupActivity([
    { kind: 'tool', run_id: 'b' },
    { kind: 'tool', run_id: 'b' },
    { kind: 'decision', run_id: 'b' },
    { kind: 'tool', run_id: 'b' },
    { kind: 'tool', run_id: 'a' },
  ]);
  expect(groups.map((g) => g.length)).toEqual([2, 1, 1, 1]);
});
it('验收状态区分原始结论与当前有效性', () => {
  expect(checkText({ changes: ['发布版本已变更'], passed: true })).toBe(
    '需要重验',
  );
  expect(checkText({ changes: [], passed: true })).toBe('验收通过');
  expect(checkText({ changes: [], passed: false })).toBe('验收未通过');
});

it('复查优先显示待答复的决策，结束后不沿用旧执行状态', () => {
  const queued = { state: 'queued' as const, summary: '收到答复后继续' };
  const decision = { kind: 'decision' as const, title: '确认发布渠道' };
  expect(reviewResult('human_review', queued, decision)).toEqual({
    state: 'waiting',
    label: '等待决策',
    reason: decision.title,
  });
  expect(reviewResult('ready', queued).label).toBe('排队中');
  const failed = { state: 'failed' as const, summary: '预览站点不存在' };
  expect(reviewResult('ready', failed)).toEqual({
    state: 'failed',
    label: '复查失败',
    reason: failed.summary,
  });
  expect(reviewResult('done', failed)).toEqual({ label: '已完成' });
  expect(
    reviewResult('ready', { state: 'succeeded', summary: '此前已通过' }),
  ).toEqual({ label: '待处理' });
});
