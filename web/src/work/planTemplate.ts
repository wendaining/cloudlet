import { graphlib } from '@dagrejs/dagre';
import { z } from 'zod';
import { executorPattern, planInputs, type DraftTask } from './plan';

const template = z.strictObject({
  request_id: z.uuid().optional(),
  title: z.string().trim().min(1).max(200),
  instructions: z.string().max(4000).default(''),
  agents: z.array(z.string().regex(executorPattern)).min(1).max(32),
  max_parallel: z.int().min(1).max(32),
  paused: z.boolean().default(false),
  tasks: z
    .array(
      z.strictObject({
        key: z.string(),
        title: z.string(),
        description: z.string().max(50000).default(''),
        agent: z.string().optional(),
        assignee_id: z.uuid().optional(),
        priority: z.enum(['low', 'normal', 'high']).default('normal'),
        review: z.boolean().default(false),
        depends_on: z.array(z.string()).max(199).default([]),
      }),
    )
    .min(1)
    .max(200),
});

export function readPlanTemplate(json: string) {
  const result = template.safeParse(JSON.parse(json));
  if (!result.success) {
    const issue = result.error.issues[0];
    const field = issue.path.join('.') || '任务组';
    if (issue.code === 'unrecognized_keys')
      throw new Error(`${field} 包含不支持的字段 ${issue.keys.join('、')}`);
    throw new Error(`请检查 ${field} 的格式和取值`);
  }
  const { tasks, request_id, ...settings } = result.data;
  if (new Set(settings.agents).size !== settings.agents.length)
    throw new Error('执行端名称重复');
  const ids = new Map(tasks.map((task, i) => [task.key, i + 1]));
  if (ids.size !== tasks.length) throw new Error('每个任务标识只能使用一次');
  const graph = new graphlib.Graph();
  const items: DraftTask[] = tasks.map(({ depends_on, ...task }, i) => {
    if (task.agent && !settings.agents.includes(task.agent))
      throw new Error(`${task.key} 指定的执行端 ${task.agent} 不在组内`);
    if (new Set(depends_on).size !== depends_on.length)
      throw new Error(`${task.key} 的前置任务重复`);
    const dependencies = depends_on.map((key) => {
      const id = ids.get(key);
      if (!id) throw new Error(`${task.key} 的前置任务 ${key} 不存在`);
      graph.setEdge(String(id), String(i + 1));
      return id;
    });
    return { ...task, id: i + 1, dependencies };
  });
  planInputs(items);
  if (graph.edgeCount() > 2000) throw new Error('每组最多支持 2000 条依赖');
  if (!graphlib.alg.isAcyclic(graph)) throw new Error('任务之间存在循环依赖');
  return { settings, items, requestID: request_id };
}
