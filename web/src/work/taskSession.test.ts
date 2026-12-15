import { expect, it } from 'vitest';
import { taskEntryPath, taskSessionKey } from './taskSession';

it('同一账号与项目使用稳定的任务记录，切换任一项后记录独立', () => {
  const user = crypto.randomUUID();
  const project = crypto.randomUUID();
  const key = taskSessionKey(user, project);
  expect(taskSessionKey(user, project)).toBe(key);
  expect(taskSessionKey(crypto.randomUUID(), project)).not.toBe(key);
  expect(taskSessionKey(user, crypto.randomUUID())).not.toBe(key);
});

it('首页只使用完整的任务编号，拒绝路径、查询参数和片段', () => {
  const project = crypto.randomUUID();
  const task = crypto.randomUUID();
  const board = `/projects/${project}`;
  expect(taskEntryPath(project, task)).toBe(`${board}/tasks/${task}`);
  for (const id of [
    null,
    '',
    '../inbox',
    task + '/runs',
    task + '?mine=true',
    task + '#tab',
    task.slice(1),
  ]) {
    expect(taskEntryPath(project, id)).toBe(board);
  }
});
