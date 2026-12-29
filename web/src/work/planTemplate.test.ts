import { describe, expect, it } from 'vitest';
import { planInputs } from './plan';
import { readPlanTemplate } from './planTemplate';

const input = {
  title: '构建报告',
  max_parallel: 2,
  agents: ['server', 'web'],
  paused: true,
  tasks: [
    { key: 'publish', title: '发布', depends_on: ['a', 'b'] },
    { key: 'a', title: '服务', agent: 'server', review: true },
    { key: 'b', title: '前端', agent: 'web', priority: 'high' },
  ],
};

describe('导入任务组', () => {
  it('保留后置声明、分派方式、暂停状态和验收条件', () => {
    const { items, settings, requestID } = readPlanTemplate(
      JSON.stringify(input),
    );
    expect(requestID).toBeUndefined();
    expect(settings).toMatchObject({ paused: true, max_parallel: 2 });
    expect(planInputs(items)).toMatchObject(input.tasks);
    items[1].key = 'backend';
    expect(planInputs(items)[0].depends_on).toEqual(['backend', 'b']);
  });

  it('拒绝格式错误、重复执行端和未知字段', () => {
    expect(() => readPlanTemplate('{')).toThrow(SyntaxError);
    for (const change of [
      { agents: ['web', 'web'] },
      { agents: ['evaluation-release'] },
      { max_parallel: 33 },
      { tasks: [] },
      { tasks: [{ key: 'a', title: '发布', command: 'pwd' }] },
    ]) {
      expect(() =>
        readPlanTemplate(JSON.stringify({ ...input, ...change })),
      ).toThrow();
    }
  });

  it('检查任务标识、执行端与前置关系', () => {
    for (const [change, error] of [
      [{ key: 'b' }, '标识'],
      [{ agent: 'review' }, '执行端'],
      [{ depends_on: ['x'] }, '不存在'],
      [{ depends_on: ['b', 'b'] }, '重复'],
      [{ depends_on: ['publish'] }, '循环依赖'],
    ] as const) {
      const tasks = input.tasks.map((t) =>
        t.key === 'a' ? { ...t, ...change } : t,
      );
      expect(() =>
        readPlanTemplate(JSON.stringify({ ...input, tasks })),
      ).toThrow(error);
    }
  });

  it('允许两千条依赖并拒绝超出上限的任务组', () => {
    const keys = Array.from({ length: 200 }, (_, i) => 'task' + i);
    const tasks = keys.map((key, i) => ({
      key,
      title: key,
      depends_on: i < 100 ? [] : keys.slice(0, 20),
    }));
    const read = () => readPlanTemplate(JSON.stringify({ ...input, tasks }));
    expect(read().items).toHaveLength(200);
    tasks[199].depends_on.push(keys[20]);
    expect(read).toThrow('2000');
  });
});
