import { expect, it } from 'vitest';
import { appendPage, joinPages } from './history';

it('重复或过期的翻页结果不能重复插入执行记录或回退游标', () => {
  const start = { items: [{ id: 42 }], next: 42 };
  const older = { items: [{ id: 25 }, { id: 14 }], next: 14 };
  const once = appendPage(start, 42, older);
  expect(once).toEqual({
    items: [{ id: 42 }, { id: 25 }, { id: 14 }],
    next: 14,
  });
  expect(appendPage(once, 42, older)).toBe(once);
  const last = appendPage(once, 14, { items: [{ id: 7 }] });
  expect(last.next).toBeUndefined();
  expect(appendPage(last, 42, older)).toBe(last);
});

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
