import { useMemo, useState } from 'react';
import { Button, Grid, Select } from 'antd';
import { Crosshair, GitFork } from 'lucide-react';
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
import { executor, nodeState } from './plan';
import { statusText } from './labels';
import s from './planGraph.module.css';

const height = 108;

function layoutNodes(nodes: PlanNode[], portrait: boolean) {
  const width = portrait ? 108 : 216;
  const graph = new Graph();
  graph.setGraph({
    rankdir: portrait ? 'TB' : 'LR',
    nodesep: portrait ? 12 : 26,
    ranksep: portrait ? 42 : 74,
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
  return { positions, edges, width };
}

type Props = {
  nodes: PlanNode[];
  visible: PlanNode[];
  to: (id: string) => string;
};

export default function PlanGraph(props: Props) {
  const { nodes, visible, to } = props;
  const [choice, setChoice] = useState(() => {
    if (nodes.length <= 12) return 'all';
    const first =
      visible.find((n) => n.requests.length) ??
      visible.find((n) => n.blockers.length) ??
      visible[0];
    return first.task.id;
  });
  const selected = nodes.find((n) => n.task.id === choice);
  return (
    <>
      <div className={s.focusTools}>
        <Select
          aria-label="定位任务关系"
          placeholder="按任务查看前置和下游"
          value={selected?.task.id}
          showSearch={{ optionFilterProp: 'label' }}
          options={nodes.map((n) => ({
            value: n.task.id,
            label: '#' + n.task.number + ' ' + n.task.title,
          }))}
          onChange={setChoice}
        />
        {selected && (
          <Button icon={<GitFork size={15} />} onClick={() => setChoice('all')}>
            完整依赖图
          </Button>
        )}
      </div>
      {selected ? (
        <Related current={selected} nodes={nodes} to={to} pick={setChoice} />
      ) : (
        <FullGraph {...props} />
      )}
    </>
  );
}

function Related({
  current,
  nodes,
  to,
  pick,
}: Omit<Props, 'visible'> & { current: PlanNode; pick: (id: string) => void }) {
  const children = nodes.filter((n) =>
    n.blockers.some((d) => d.id === current.task.id),
  );
  const byID = new Map(nodes.map((n) => [n.task.id, n]));
  function list(title: string, tasks: Schema['WorkPlanBlocker'][]) {
    return (
      <section aria-label={title} className={s.neighbours}>
        <h3>
          {title} <span>{tasks.length}</span>
        </h3>
        {!tasks.length && <p>没有{title}</p>}
        {tasks.map((task) => {
          const node = byID.get(task.id);
          return (
            <div key={task.id} className={s.relation}>
              <Link to={to(task.id)}>
                <span>
                  #{task.number}{' '}
                  {node ? nodeState(node).label : statusText[task.status]}
                </span>
                <strong>{task.title}</strong>
              </Link>
              {node && (
                <Button
                  type="text"
                  icon={<Crosshair size={15} />}
                  aria-label={'查看 #' + task.number + ' 的关系'}
                  title="以此任务为中心"
                  onClick={() => pick(task.id)}
                />
              )}
            </div>
          );
        })}
      </section>
    );
  }
  const state = nodeState(current);
  return (
    <section aria-label="任务依赖图" className={s.related}>
      {list('前置任务', current.blockers)}
      <Link className={s.center} to={to(current.task.id)}>
        <span>
          #{current.task.number} {state.label}
        </span>
        <strong>{current.task.title}</strong>
        {state.note && <p>{state.note}</p>}
      </Link>
      {list(
        '直接下游',
        children.map((n) => n.task),
      )}
    </section>
  );
}

function FullGraph({ nodes, visible, to }: Props) {
  const portrait = Grid.useBreakpoint().md === false;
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
  const { positions, edges, width } = useMemo(
    () => layoutNodes(included, portrait),
    [included, portrait],
  );
  const byID = new Map(nodes.map((n) => [n.task.id, n]));
  const items: Node[] = positions.map(({ task, position }) => {
    const node = byID.get(task.id);
    const state = node && nodeState(node);
    const agent = node && executor(node);
    return {
      id: task.id,
      position,
      width,
      height,
      sourcePosition: portrait ? Position.Bottom : Position.Right,
      targetPosition: portrait ? Position.Top : Position.Left,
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
    <section
      aria-label="任务依赖图"
      className={s.graph}
      data-portrait={portrait}
    >
      <ReactFlow
        nodes={items}
        edges={edges}
        key={String(portrait) + items.map((n) => n.id).join(',')}
        fitView
        fitViewOptions={{ padding: portrait ? 0.08 : 0.14, maxZoom: 1.1 }}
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
      <p>
        {portrait ? '从上至下' : '从左至右'}
        查看前置关系，实线表示前置任务已完成。
      </p>
    </section>
  );
}
