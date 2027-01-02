import { describe, expect, it } from 'vitest';
import { planInputs, unavailableBlockers, type DraftTask } from './plan';

function draft(
  id: number,
  key: string,
  dependencies: number[] = [],
): DraftTask {
  return {
    id,
    key,
    title: key,
    priority: 'normal',
    description: '',
    review: false,
    dependencies,
  };
}

describe('任务组清单', () => {
  it('分派成员时由本人选择执行端', () => {
    const task = {
      ...draft(1, 'design'),
      assignee_id: '4b9cf7b4-3b00-4fe3-bee5-7f101c0e639d',
    };
    expect(planInputs([task])[0].assignee_id).toBe(task.assignee_id);
    expect(() => planInputs([{ ...task, agent: 'other' }])).toThrow('本人');
  });
  it('重命名和排序后使用新标识，保留汇合关系与执行端', () => {
    const tasks = [
      { ...draft(4, 'release', [2, 3]), agent: 'release', review: true },
      draft(1, 'source'),
      draft(2, 'catalog', [1]),
      draft(3, 'assets', [1]),
    ];
    expect(unavailableBlockers(tasks, 1)).toEqual(new Set([1, 2, 3, 4]));
    expect(unavailableBlockers(tasks, 3)).toEqual(new Set([3, 4]));
    tasks[2].key = 'index';
    expect(planInputs(tasks)[0]).toMatchObject({
      key: 'release',
      agent: 'release',
      review: true,
      depends_on: ['index', 'assets'],
    });
  });
  it('在提交前检查空标题、重复标识、失效引用和任务上限', () => {
    expect(() => planInputs([])).toThrow('200');
    expect(() =>
      planInputs([draft(1, 'duplicate'), draft(2, 'duplicate')]),
    ).toThrow('标识');
    expect(() => planInputs([{ ...draft(1, 'a'), title: ' ' }])).toThrow(
      '标题',
    );
    expect(() => planInputs([draft(2, 'b', [1])])).toThrow('移除');
    const tasks = Array.from({ length: 200 }, (_, i) => draft(i, 't' + i));
    expect(planInputs(tasks)).toHaveLength(200);
    expect(() => planInputs([...tasks, draft(200, 'extra')])).toThrow('200');
  });
});
