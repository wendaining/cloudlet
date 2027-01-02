import { lazy, Suspense, useEffect, useState, type ReactNode } from 'react';
import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { Button, Input, Modal, Popconfirm, Segmented, Select } from 'antd';
import {
  Bot,
  Check,
  CircleAlert,
  Columns3,
  GitCommitHorizontal,
  GitFork,
  ListChecks,
  Pause,
  Play,
  Plus,
  RotateCw,
  Search,
  Square,
  Terminal,
} from 'lucide-react';
import { Link, useSearchParams } from 'react-router';
import { useChange, useExecutors, useWorkspace } from './hooks';
import type { Plan, PlanDetail, PlanNode, Schema } from './api';
import { Decision, EmptyState, Hint, Loading, Priority } from './Shared';
import { executor, nodeState, planColumns, planState } from './plan';
import { runTime, timeSpan } from './labels';
import b from './board.module.css';
import s from './plans.module.css';

const Compare = lazy(() =>
  import('./WorkspaceView').then((m) => ({ default: m.Compare })),
);
const Team = lazy(() =>
  import('./WorkspaceView').then((m) => ({ default: m.TaskArchive })),
);
const PlanForm = lazy(() => import('./PlanForm'));
const PlanGraph = lazy(() => import('./PlanGraph'));

export default function Plans({ views }: { views: ReactNode }) {
  const { project, session, canWrite, api } = useWorkspace();
  const [params, setParams] = useSearchParams();
  const [creating, setCreating] = useState(false);
  const list = useInfiniteQuery({
    queryKey: ['work', session.user.id, project.id, 'plans'],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) => api.plans(pageParam),
    getNextPageParam: (page) => page.next_before,
    refetchInterval: (query) => (query.state.error ? false : 7500),
  });
  const plans = list.data?.pages.flatMap((p) => p.plans) ?? [];
  const selected = params.get('plan') || plans[0]?.id;
  // Pin the first selection before another dispatcher creates a newer group.
  useEffect(() => {
    if (!selected || params.get('plan')) return;
    const next = new URLSearchParams(params);
    next.set('plan', selected);
    setParams(next, { replace: true });
  }, [params, selected, setParams]);
  const detail = useQuery({
    queryKey: ['work', session.user.id, project.id, 'plan', selected],
    queryFn: () => api.plan(selected!),
    enabled: !!selected,
    refetchInterval: (q) =>
      q.state.error
        ? false
        : q.state.data?.plan.state === 'running'
          ? 3000
          : 7500,
  });
  const choose = (id: string) => {
    const next = new URLSearchParams(params);
    next.set('plan', id);
    setParams(next);
  };
  const current = detail.data?.plan;
  const choices = plans.map((p) => (p.id === current?.id ? current : p));
  if (current && !choices.some((p) => p.id === current.id))
    choices.unshift(current);
  return (
    <section className={b.queue} aria-label="任务组">
      <div className={s.top}>
        <div className={b.line}>
          {views}
          {canWrite && (
            <Button
              type="primary"
              icon={<Plus size={16} />}
              onClick={() => setCreating(true)}
            >
              新建任务组
            </Button>
          )}
        </div>
        {choices.length > 0 && (
          <div className={s.header}>
            <Select
              aria-label="切换任务组"
              className={s.picker}
              variant="borderless"
              value={current?.id ?? (detail.error ? undefined : selected)}
              placeholder="选择任务组"
              showSearch={{ optionFilterProp: 'label' }}
              onChange={choose}
              options={choices.map((p) => ({ label: p.title, value: p.id }))}
              popupRender={(menu) => (
                <>
                  {menu}
                  {list.hasNextPage && (
                    <Button
                      type="text"
                      block
                      loading={list.isFetchingNextPage}
                      onClick={() => void list.fetchNextPage()}
                    >
                      加载更早的任务组
                    </Button>
                  )}
                </>
              )}
            />
            {current && <Controls plan={current} />}
          </div>
        )}
      </div>
      <Hint error={list.error ?? detail.error} />
      {list.isPending || (selected && detail.isPending) ? (
        <Loading />
      ) : detail.data ? (
        <PlanView
          key={detail.data.plan.id}
          detail={detail.data}
          observedAt={detail.dataUpdatedAt}
        />
      ) : (
        !selected &&
        !list.error && (
          <EmptyState
            icon={<GitFork size={24} />}
            title="还没有任务组"
            body={
              canWrite
                ? '一次添加多项任务，指定前置关系和负责执行的 Agent。'
                : '项目成员创建任务组后，可在这里查看进度。'
            }
          />
        )
      )}
      {creating && (
        <Suspense fallback={<Loading />}>
          <PlanForm
            close={() => setCreating(false)}
            saved={(value) => {
              setCreating(false);
              choose(value.plan.id);
            }}
          />
        </Suspense>
      )}
    </section>
  );
}

function Controls({ plan }: { plan: Plan }) {
  const { api, session, canWrite } = useWorkspace();
  const change = useChange();
  const manage = canWrite && plan.created_by === session.user.id;
  const running = plan.state === 'running';
  const done = plan.done_count === plan.task_count;
  const update = (
    body: Omit<Schema['UpdateWorkPlanRequest'], 'expected_version'>,
  ) =>
    change.mutate(() =>
      api.updatePlan(plan.id, { ...body, expected_version: plan.version }),
    );
  return (
    <>
      <span className={s.state} data-state={done ? 'done' : plan.state}>
        {done ? '已完成' : planState[plan.state]}
      </span>
      <span className={s.total}>
        {plan.done_count} / {plan.task_count} 已完成
      </span>
      <div className={s.manage}>
        <span>{plan.running_count} 项执行中</span>
        {manage && !done ? (
          <Select
            aria-label="并发上限"
            prefix="并发上限"
            className={s.limit}
            value={plan.max_parallel}
            onChange={(value) => update({ max_parallel: value })}
            disabled={change.isPending}
            options={Array.from({ length: 32 }, (_, i) => ({
              value: i + 1,
              label: String(i + 1),
            }))}
          />
        ) : (
          <span>并发上限 {plan.max_parallel}</span>
        )}
        {manage && !done && (
          <>
            <Button
              icon={running ? <Pause size={15} /> : <Play size={15} />}
              disabled={change.isPending}
              onClick={() => update({ state: running ? 'paused' : 'running' })}
            >
              {running ? '暂停领取' : '继续执行'}
            </Button>
            {plan.state !== 'stopped' && (
              <Popconfirm
                title="停止任务组执行？"
                description="当前执行权会被收回，未完成的任务将等待继续。"
                okText="停止执行"
                cancelText="取消"
                onConfirm={() => update({ state: 'stopped' })}
              >
                <Button
                  danger
                  icon={<Square size={14} />}
                  disabled={change.isPending}
                >
                  停止
                </Button>
              </Popconfirm>
            )}
          </>
        )}
      </div>
      <Hint error={change.error} />
    </>
  );
}

function PlanView({
  detail,
  observedAt,
}: {
  detail: PlanDetail;
  observedAt: number;
}) {
  const { plan, nodes } = detail;
  const workspace = useWorkspace();
  const { canWrite, session, connect } = workspace;
  const [params, setParams] = useSearchParams();
  const [query, setQuery] = useState('');
  const [agent, setAgent] = useState<string>();
  const [request, setRequest] = useState<string>();
  const [compare, setCompare] = useState(false);
  const [retry, setRetry] = useState<PlanNode>();
  const contacts = useExecutors(workspace);
  const pending = nodes
    .flatMap((n) => n.requests)
    .find((r) => r.id === request);
  const mine = canWrite && plan.created_by === session.user.id;
  const hasEdges = nodes.some((n) => n.blockers.length);
  const graph = hasEdges && params.get('layout') === 'graph';
  const agents = Array.from(
    new Set([...plan.agents, ...nodes.map(executor).filter(Boolean)]),
  );
  const byAgent = agents.length > 1 && params.get('layout') === 'agents';
  const search = query.toLowerCase().trim();
  const filtered = nodes.filter((node) => {
    const { task, key } = node;
    const assigned = executor(node);
    return (
      (!agent || !assigned || agent === assigned) &&
      (!search ||
        [task.title, key, '#' + task.number, assigned].some((value) =>
          value.toLowerCase().includes(search),
        ))
    );
  });
  const columns = planColumns(filtered, plan.agents, byAgent);
  const single = columns.filter((c) => c.items.length > 0).length === 1;
  const chooseLayout = (value: string) => {
    const next = new URLSearchParams(params);
    next.set('plan', plan.id);
    if (value !== 'progress') next.set('layout', value);
    else next.delete('layout');
    setParams(next, { replace: true });
  };
  const taskPath = '/projects/' + plan.project_id + '/tasks/';
  const back = new URLSearchParams(params);
  back.set('plan', plan.id);
  const to = (id: string) => taskPath + id + '?' + back.toString();
  return (
    <>
      <div className={s.overview}>
        <progress
          aria-label="任务组完成进度"
          value={plan.done_count}
          max={plan.task_count}
        />
        {plan.instructions && <p>{plan.instructions}</p>}
        <div className={s.team}>
          {plan.agents.map((name) => {
            const contact =
              mine && contacts.data?.executors.find((e) => e.agent === name);
            const busy = nodes.filter(
              (n) => n.run?.state === 'running' && n.run.agent === name,
            ).length;
            const label = (
              <>
                <Bot size={15} />
                <b>{name}</b>
                {contact && contact.recent ? (
                  <span className={s.online}>最近联系</span>
                ) : mine && contacts.data ? (
                  <span>
                    {contact && contact.last_seen_at ? '联系超时' : '尚未联系'}
                  </span>
                ) : null}
                {busy > 0 && <span>{busy} 项执行中</span>}
              </>
            );
            return mine ? (
              <button
                type="button"
                key={name}
                onClick={() => connect(name, plan)}
                aria-label={'连接执行端 ' + name}
              >
                {label}
                <Terminal size={14} />
              </button>
            ) : (
              <div key={name}>{label}</div>
            );
          })}
        </div>
        {mine && <Hint error={contacts.error} />}
      </div>
      {compare && (
        <Suspense fallback={<Loading />}>
          <Compare nodes={nodes} close={() => setCompare(false)} />
        </Suspense>
      )}
      <div className={s.tools}>
        {nodes.length > 1 && (
          <Button
            icon={<Columns3 size={15} />}
            onClick={() => setCompare(true)}
          >
            比较方案
          </Button>
        )}
        <Input
          className={s.search}
          placeholder="搜索标题、编号或执行端"
          aria-label="搜索组内任务"
          prefix={<Search size={15} />}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          allowClear
        />
        {agents.length > 1 && (
          <Select
            aria-label="筛选执行端"
            value={agent}
            placeholder="全部执行端"
            options={agents.map((value) => ({ value, label: value }))}
            onChange={setAgent}
            allowClear
          />
        )}
        {(hasEdges || agents.length > 1) && (
          <Segmented
            aria-label="任务组视图"
            value={graph ? 'graph' : byAgent ? 'agents' : 'progress'}
            onChange={chooseLayout}
            options={[
              {
                label: '执行进度',
                value: 'progress',
                icon: <Columns3 size={14} />,
              },
              ...(agents.length > 1
                ? [
                    {
                      label: '按执行端',
                      value: 'agents',
                      icon: <Bot size={14} />,
                    },
                  ]
                : []),
              ...(hasEdges
                ? [
                    {
                      label: '依赖图',
                      value: 'graph',
                      icon: <GitFork size={14} />,
                    },
                  ]
                : []),
            ]}
          />
        )}
      </div>
      {!filtered.length ? (
        <EmptyState title="没有符合条件的任务" />
      ) : graph ? (
        <Suspense fallback={<Loading />}>
          <PlanGraph
            key={filtered.map((n) => n.task.id).join(',')}
            nodes={nodes}
            visible={filtered}
            to={to}
          />
        </Suspense>
      ) : (
        <div
          className={b.kanban + ' ' + s.columns}
          data-team={byAgent}
          data-filtered={Boolean(query || agent)}
          data-single={single}
        >
          {columns.map(({ key, label, items: group }) => {
            return (
              <section
                key={key}
                className={b.lane}
                data-empty={!group.length}
                aria-label={label}
              >
                <h3>
                  {label}
                  <span>{group.length}</span>
                </h3>
                {group.map((node) => (
                  <TaskCard
                    key={node.task.id}
                    node={node}
                    observedAt={observedAt}
                    to={to}
                    mine={mine}
                    review={setRequest}
                    retry={setRetry}
                  />
                ))}
              </section>
            );
          })}
        </div>
      )}
      {pending && (
        <Modal
          open
          title={pending.review_run_id ? '验收任务' : '处理请求'}
          onCancel={() => setRequest(undefined)}
          footer={null}
        >
          <Decision request={pending} userID={session.user.id} />
        </Modal>
      )}
      {retry && (
        <Retry plan={plan} node={retry} close={() => setRetry(undefined)} />
      )}
    </>
  );
}

function TaskCard({
  node,
  observedAt,
  to,
  mine,
  review,
  retry,
}: {
  node: PlanNode;
  observedAt: number;
  to: (id: string) => string;
  mine: boolean;
  review: (id: string) => void;
  retry: (n: PlanNode) => void;
}) {
  const { task, run, blockers, requests } = node;
  const { session, members, api, canWrite } = useWorkspace();
  const accept = useChange();
  const [expanded, setExpanded] = useState(false);
  const owner = members.find((m) => m.user_id === task.owner_id);
  const commit =
    task.git_commit ?? (run?.state === 'waiting' ? run.git_commit : undefined);
  const { lane, label, note } = nodeState(node);
  const request = requests.find((r) => r.recipient_id === session.user.id);
  const agent = executor(node);
  const needsRetry =
    mine &&
    !node.assignee_id &&
    task.status === 'ready' &&
    run &&
    ['failed', 'interrupted', 'cancelled', 'waiting'].includes(run.state);
  const Icon =
    lane === 'done'
      ? Check
      : lane === 'attention'
        ? CircleAlert
        : lane === 'running'
          ? Bot
          : ListChecks;
  return (
    <article
      className={s.card}
      data-lane={lane}
      aria-label={'任务 ' + task.title}
    >
      <Link to={to(task.id)} className={s.open}>
        <div className={s.row}>
          <b>
            <Icon size={14} />
            {label}
          </b>
          <span>#{task.number}</span>
          <Priority task={task} />
          {run?.state === 'running' && run.started_at && (
            <time title="本轮用时" className={s.elapsed}>
              {timeSpan(runTime(run, observedAt))}
            </time>
          )}
        </div>
        <strong>{task.title}</strong>
        {note && <p title={note}>{note}</p>}
      </Link>
      {blockers.length > 0 && (
        <div className={s.parents}>
          <GitFork size={13} aria-label="前置任务" />
          {blockers.map((dep) => (
            <Link
              key={dep.id}
              to={to(dep.id)}
              title={dep.title}
              data-done={dep.status === 'done'}
            >
              #{dep.number}
            </Link>
          ))}
        </div>
      )}
      <div className={s.row}>
        <span>
          <Bot size={14} />
          {agent || (node.assignee_id ? '待选择执行端' : '共享领取')}
        </span>
        {node.review && task.status !== 'done' && <span>人工验收</span>}
        {owner && <span>{owner.email}</span>}
        {commit && (
          <span title={commit}>
            <GitCommitHorizontal size={14} />
            {commit.slice(0, 8)}
          </span>
        )}
      </div>
      {node.assignee_id === session.user.id &&
        canWrite &&
        !node.accepted_at &&
        !['closed', 'done'].includes(task.status) && (
          <>
            <Button
              size="small"
              type="primary"
              loading={accept.isPending}
              onClick={() =>
                accept.mutate(() =>
                  api.transition(task.id, {
                    action: 'accept_card',
                    expected_version: task.version,
                  }),
                )
              }
            >
              认领任务
            </Button>
            <Hint error={accept.error} />
          </>
        )}
      {request && (
        <Button type="primary" size="small" onClick={() => review(request.id)}>
          {request.review_run_id ? '验收任务' : '答复请求'}
        </Button>
      )}
      {run?.started_at && (
        <>
          <Button
            type="text"
            size="small"
            aria-expanded={expanded}
            onClick={() => setExpanded(!expanded)}
          >
            {expanded ? '收起工作记录' : '子任务与版本'}
          </Button>
          {expanded && (
            <Suspense fallback={<Loading />}>
              <Team task={task} compact />
            </Suspense>
          )}
        </>
      )}
      {needsRetry && (
        <Button
          size="small"
          icon={<RotateCw size={13} />}
          onClick={() => retry(node)}
        >
          重新分派
        </Button>
      )}
    </article>
  );
}

function Retry({
  node,
  plan,
  close,
}: {
  node: PlanNode;
  plan: Plan;
  close: () => void;
}) {
  const { api } = useWorkspace();
  const [agent, setAgent] = useState(node.run?.agent ?? plan.agents[0]);
  const change = useChange(close);
  return (
    <Modal
      open
      title="重新分派任务"
      onCancel={close}
      okText="重新分派"
      cancelText="取消"
      confirmLoading={change.isPending}
      onOk={() =>
        change.mutate(() =>
          api.queue(node.task.id, {
            agent,
            expected_version: node.task.version,
            retries: 1,
          }),
        )
      }
    >
      <p>{node.task.title}</p>
      <Select
        style={{ width: '100%', marginBlock: 12 }}
        aria-label="重新分派给"
        value={agent}
        onChange={setAgent}
        options={plan.agents.map((value) => ({ value, label: value }))}
      />
      <Hint error={change.error} />
    </Modal>
  );
}
