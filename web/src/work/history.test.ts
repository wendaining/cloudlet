import { expect, it } from 'vitest';
import { joinPages } from './history';

it('任务活动编号不连续时按交叠事件拼接，保留已读取的尾页和下一页游标', () => {
  const items = [32, 28, 23, 2].map((id) => ({ id }));
  const saved = { items, next: 2 };
  expect(joinPages([{ id: 48 }, { id: 32 }], saved)).toEqual({
    items: [{ id: 48 }, ...items],
    next: 2,
  });
  expect(joinPages([{ id: 52 }, { id: 50 }], saved)).toBeUndefined();
  expect(joinPages([...items], saved)).toBe(saved);
});

it('保留最新执行状态，避免重复显示处于分页边界的尝试', () => {
  const saved = {
    items: [
      { id: 'second', state: 'running' },
      { id: 'first', state: 'waiting' },
    ],
  };
  const latest = [
    { id: 'third', state: 'queued' },
    { id: 'second', state: 'failed' },
  ];
  expect(joinPages(latest, saved)?.items).toEqual([...latest, saved.items[1]]);
  expect(saved.items[0].state).toBe('running');
});
