import { it, expect } from 'vitest';
import { attention } from './status';

it('区分资源目标、实际状态和副本数量', () => {
  expect(attention('active', 'running', { running: 2, desired: 2 })).toBe('');
  expect(attention('active', 'running', { running: 1, desired: 2 })).toBe(
    '副本数不符',
  );
  for (const actual of [
    'paused',
    'exited',
    'absent',
    'mixed',
    'dead',
    'restarting',
  ]) {
    expect(attention('active', actual)).toBe('运行状态异常');
  }
  expect(attention('failed', 'absent')).toBe('交付失败');
  expect(attention('retired', 'running')).toBe('仍有执行占用资源');
  expect(attention('stopped', 'absent')).toBe('');
  expect(attention('pending', 'created')).toBe('');
});
