import { useMemo } from 'react';
import { Link } from 'react-router';
import {
  Background,
  Controls,
  Position,
  ReactFlow,
  type Edge,
  type Node,
} from '@xyflow/react';
import { Graph, layout } from '@dagrejs/dagre';
import '@xyflow/react/dist/style.css';
import type { PlanNode, Schema } from './api';
import { nodeState } from './plan';
import { statusText } from './labels';
import s from './planGraph.module.css';

const width = 216;
const height = 108;

function layoutNodes(nodes: PlanNode[]) {
  const graph = new Graph();
  graph.setGraph({
    rankdir: 'LR',
    nodesep: 26,
    ranksep: 74,
    ranker: 'longest-path',
  });
  graph.setDefaultEdgeLabel(() => ({}));
  const tasks = new Map<string, Schema['WorkPlanBlocker']>();
  for (const node of nodes) {
    tasks.set(node.task.id, node.task);
    for (const dep of node.blockers) tasks.set(dep.id, dep);
  }
  for (const id of tasks.keys()) graph.setNode(id, { width, height });
  const edges: Edge[] = [];
  for (const { task, blockers } of nodes) {
    for (const dep of blockers) {
      graph.setEdge(dep.id, task.id);
      const completed = dep.status === 'done';
      edges.push({
        id: dep.id + ':' + task.id,
        source: dep.id,
        target: task.id,
        style: {
          stroke: completed ? 'var(--green)' : '#99a5c0',
          strokeWidth: 1.6,
          strokeDasharray: completed ? undefined : '5 4',
        },
        ariaLabel: '#' + task.number + ' 依赖 #' + dep.number,
      });
    }
  }
  layout(graph);
  const positions = [...tasks.values()].map((task) => {
    const { x, y } = graph.node(task.id);
    return { task, position: { x: x - width / 2, y: y - height / 2 } };
  });
  return { positions, edges };
}

export default function PlanGraph({
  nodes,
  visible,
  to,
}: {
  nodes: PlanNode[];
  visible: PlanNode[];
  to: (id: string) => string;
}) {
  const ids = new Set(visible.map((n) => n.task.id));
  const filtering = visible.length !== nodes.length;
  const context = new Set(visible.flatMap((n) => n.blockers.map((d) => d.id)));
  const included = filtering
    ? nodes.filter(
        (n) =>
          ids.has(n.task.id) ||
          context.has(n.task.id) ||
          n.blockers.some((d) => ids.has(d.id)),
      )
    : nodes;
  const { positions, edges } = useMemo(() => layoutNodes(included), [included]);
  const byID = new Map(nodes.map((n) => [n.task.id, n]));
  const items: Node[] = positions.map(({ task, position }) => {
    const node = byID.get(task.id);
    const state = node && nodeState(node);
    const agent =
      node?.run && node.run.state !== 'queued' ? node.run.agent : node?.agent;
    return {
      id: task.id,
      position,
      width,
      height,
      sourcePosition: Position.Right,
      targetPosition: Position.Left,
      className: s.node,
      style: { opacity: filtering && !ids.has(task.id) ? 0.6 : 1 },
      data: {
        label: (
          <Link
            className={s.link + ' nopan'}
            title={task.title}
            data-state={state?.lane}
            to={to(task.id)}
          >
            <span>
              #{task.number} <b>{state?.label ?? statusText[task.status]}</b>
            </span>
            <strong>{task.title}</strong>
            <small>{node ? agent || '共享领取' : '组外前置任务'}</small>
          </Link>
        ),
      },
    };
  });
  return (
    <section aria-label="任务依赖图" className={s.graph}>
      <ReactFlow
        nodes={items}
        edges={edges}
        key={items.map((n) => n.id).join(',')}
        fitView
        fitViewOptions={{ padding: 0.14, maxZoom: 1.1 }}
        minZoom={0.08}
        maxZoom={2}
        nodesDraggable={false}
        nodesConnectable={false}
        elementsSelectable={false}
        nodesFocusable={false}
        edgesFocusable={false}
      >
        <Background gap={20} size={1} color="#ced4e6" />
        <Controls showInteractive={false} />
      </ReactFlow>
      <p>从左至右查看前置关系，实线表示前置任务已完成。</p>
    </section>
  );
}
