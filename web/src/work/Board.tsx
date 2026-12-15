import { useState } from 'react';
import { Button, Input, Segmented, Select } from 'antd';
import {
  Columns3,
  Inbox,
  List,
  Plus,
  Search,
  SlidersHorizontal,
} from 'lucide-react';
import {
  Link,
  useLocation,
  useNavigate,
  useParams,
  useSearchParams,
} from 'react-router';
import { useQuery } from '@tanstack/react-query';
import { useTasks, useWorkspace } from './hooks';
import { useRememberTask } from './taskSession';
import type { Task } from './api';
import { activeRun, date, options, statusText, taskContext } from './labels';
import { EmptyState, Hint, Loading, Priority, Status } from './Shared';
import { TaskPanel } from './TaskPanel';
import { TaskForm } from './TaskForm';
import s from './board.module.css';

const groups: { label: string; states: Task['status'][] }[] = [
  { label: '待处理', states: ['ready', 'parked'] },
  { label: '进行中', states: ['in_progress'] },
  { label: '等待与评审', states: ['human_review', 'waiting'] },
  { label: '已结束', states: ['done', 'closed'] },
];

export default function Board() {
  const { project, session, canWrite, api } = useWorkspace();
  const { taskID } = useParams();
  const [params, setParams] = useSearchParams();
  const location = useLocation();
  const [create, setCreate] = useState(false);
  const navigate = useNavigate();
  const root = '/projects/' + project.id;
  const board = params.get('view') === 'board';
  const trial = params.get('trial') === 'true';
  const mine = !trial && params.get('mine') === 'true';
  const search = params.get('q') ?? '';
  const status = options(statusText).find(
    (o) => o.value === params.get('status'),
  )?.value;
  const list = useTasks({
    q: search || undefined,
    mine: mine || undefined,
    trial,
    status,
  });
  const checks = useQuery({
    queryKey: ['work', session.user.id, project.id, 'checks'],
    queryFn: () => api.checks({ limit: 100 }),
    refetchInterval: 12000,
  });
  const update = (key: string, value?: string) => {
    const next = new URLSearchParams(params);
    if (key === 'mine' || key === 'trial') {
      next.delete('mine');
      next.delete('trial');
    }
    if (value) next.set(key, value);
    else next.delete(key);
    if (taskID)
      navigate({ pathname: root, search: next.toString() }, { replace: true });
    else setParams(next, { replace: true });
  };
  const tasks = list.data?.pages.flatMap((page) => page.tasks) ?? [];
  const selected = taskID ?? tasks[0]?.id;
  const detail = useQuery({
    queryKey: ['work', session.user.id, project.id, 'task', selected],
    queryFn: () => api.task(selected!),
    enabled: Boolean(selected) && (!board || Boolean(taskID)),
    refetchInterval: (query) =>
      query.state.error
        ? false
        : query.state.data && activeRun(query.state.data.runs)
          ? 2500
          : 7500,
  });
  useRememberTask(session.user.id, project.id, taskID, detail);
  const back = root + location.search;
  const to = (t: Task) => root + '/tasks/' + t.id + location.search;
  const createButton = canWrite ? (
    <Button
      type="primary"
      icon={<Plus size={16} />}
      onClick={() => setCreate(true)}
    >
      新建任务
    </Button>
  ) : null;
  const more = list.hasNextPage && (
    <Button
      block
      type="text"
      loading={list.isFetchingNextPage}
      onClick={() => void list.fetchNextPage()}
    >
      加载更多任务
    </Button>
  );
  function row(item: Task) {
    const selectedDetail =
      !board && detail.data?.task.id === item.id ? detail.data : undefined;
    const task = selectedDetail?.task ?? item;
    const check = selectedDetail
      ? selectedDetail.check
      : checks.data?.checks.find((c) => c.task_id === task.id);
    const context = taskContext(task);
    return (
      <Link
        to={to(task)}
        key={task.id}
        className={s.task}
        data-selected={!board && task.id === selected}
        aria-current={!board && task.id === selected ? 'page' : undefined}
      >
        <div>
          <Status status={task.status} />
          <span>#{task.number}</span>
          <time>{date(task.updated_at)}</time>
        </div>
        <strong>{task.title}</strong>
        {context && <p>{context}</p>}
        {(task.priority !== 'normal' || task.tags.length > 0 || check) && (
          <div className={s.tags}>
            <Priority task={task} />
            {check && (
              <b data-ok={check.passed && !check.changes.length}>
                {check.changes.length
                  ? '需要重验'
                  : check.passed
                    ? '验收通过'
                    : '未通过'}
              </b>
            )}
            {task.tags.slice(0, 2).map((t) => (
              <span key={t}>{t}</span>
            ))}
          </div>
        )}
      </Link>
    );
  }
  const empty = !tasks.length && !list.error && !list.isPending;
  const filters = !!(status || mine || search || trial);
  return (
    <main
      className={s.board}
      data-kanban={board}
      data-detail={!!taskID}
      data-empty={empty && !taskID}
    >
      {!(board && taskID) && (
        <section className={s.queue} aria-label="任务列表">
          <div className={s.toolbar}>
            <div className={s.line}>
              <Segmented
                aria-label="任务视图"
                value={board ? 'board' : 'list'}
                onChange={(v) =>
                  update('view', v === 'list' ? undefined : 'board')
                }
                options={[
                  { label: '列表', value: 'list', icon: <List size={15} /> },
                  {
                    label: '看板',
                    value: 'board',
                    icon: <Columns3 size={15} />,
                  },
                ]}
              />
              {createButton}
            </div>
            <div className={s.filters}>
              <Input
                placeholder="搜索任务"
                aria-label="搜索任务"
                allowClear
                prefix={<Search size={15} />}
                value={search}
                onChange={(e) => update('q', e.target.value)}
              />
              <Select
                aria-label="按状态筛选"
                value={status}
                placeholder="全部状态"
                options={options(statusText)}
                allowClear
                onChange={(v) => update('status', v)}
                prefix={<SlidersHorizontal size={14} />}
              />
            </div>
            <div className={s.toggle}>
              <button
                aria-pressed={!mine && !trial}
                onClick={() => update('mine')}
              >
                项目任务
              </button>
              <button
                aria-pressed={mine}
                onClick={() => update('mine', 'true')}
              >
                我负责的
              </button>
              <button
                aria-pressed={trial}
                onClick={() => update('trial', 'true')}
              >
                对照评测
              </button>
              <span>
                {tasks.length}
                {list.hasNextPage ? '+' : ''} 项
              </span>
            </div>
          </div>
          <Hint error={list.error ?? checks.error} />
          {list.isPending ? (
            <Loading />
          ) : empty ? (
            <EmptyState
              icon={<Inbox size={24} />}
              title={filters ? '没有符合条件的任务' : '开始第一项任务'}
              body={
                filters
                  ? '调整搜索或筛选条件后再查看。'
                  : canWrite
                    ? '写下要交付的结果，分派给本地 Agent，或由自己开始。'
                    : '项目成员创建的任务会出现在这里。'
              }
            >
              {filters ? (
                <Button onClick={() => navigate(root)}>清除筛选</Button>
              ) : null}
            </EmptyState>
          ) : board ? (
            <div className={s.kanban}>
              {groups.map((group) => {
                const items = tasks.filter((t) =>
                  group.states.includes(t.status),
                );
                return (
                  <section className={s.lane} key={group.label}>
                    <h3>
                      {group.label}
                      <span>{items.length}</span>
                    </h3>
                    {items.map(row)}
                  </section>
                );
              })}
            </div>
          ) : (
            <div className={s.list}>{tasks.map(row)}</div>
          )}
          {more}
        </section>
      )}
      {selected && (!board || taskID) && (
        <section className={s.detail}>
          <TaskPanel
            key={selected}
            detail={detail}
            back={back}
            fullscreen={board}
          />
        </section>
      )}
      {create && (
        <TaskForm
          close={() => setCreate(false)}
          saved={(task) => {
            setCreate(false);
            navigate(root + '/tasks/' + task.id);
          }}
        />
      )}
    </main>
  );
}
