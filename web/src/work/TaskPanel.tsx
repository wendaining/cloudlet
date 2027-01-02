import { lazy, Suspense, useEffect, useEffectEvent, useState } from 'react';
import { type UseQueryResult } from '@tanstack/react-query';
import { Button, Checkbox, Form, Input, Popconfirm, Select, Tabs } from 'antd';
import {
  ChevronLeft,
  ChevronDown,
  CircleDot,
  FileText,
  GitPullRequest,
  Link2,
  ListChecks,
  MessagesSquare,
  Plus,
  UserRound,
  X,
} from 'lucide-react';
import { Link, useLocation, useNavigate } from 'react-router';
import { type Detail } from './api';
import { agentLabel, date, runText, taskContext, taskSection } from './labels';
import { useWorkspace, useChange, useTasks } from './hooks';
import {
  Decision,
  EmptyState,
  Hint,
  Loading,
  Priority,
  Status,
  Tags,
} from './Shared';
import { ActivityStream, Trace } from './Trace';
import { useTimeline } from './history';
import { Actions } from './Actions';
import { WatchButton } from './ActivityFeed';
import { QueuedExecutor } from './Executors';
import { Evidence, EvidenceBar } from './Evidence';
import { TaskKnowledge } from './TaskKnowledge';
import s from './panel.module.css';

const TaskArchive = lazy(() =>
  import('./WorkspaceView').then((m) => ({ default: m.TaskArchive })),
);
const Resources = lazy(() => import('./Resources'));
const Evaluations = lazy(() => import('./Evaluations'));

function Checklist({ detail }: { detail: Detail }) {
  const { api, canWrite, project } = useWorkspace();
  const { task, checklist, dependencies } = detail;
  const running = detail.runs.some((r) => r.state === 'running');
  const writable =
    canWrite && !running && !['closed', 'done'].includes(task.status);
  const [form] = Form.useForm<{ title: string }>();
  const [q, setQ] = useState('');
  const all = useTasks({ q: q || undefined });
  const steps = useChange(() => form.resetFields());
  const deps = useChange();
  const options = all.data?.pages
    .flatMap((p) => p.tasks)
    .filter(
      (t) =>
        t.id !== task.id && !dependencies.some((d) => d.blocker_id === t.id),
    )
    .map((t) => ({ label: `#${t.number} ${t.title}`, value: t.id }));
  return (
    <div className={s.plan}>
      <h3>
        <ListChecks size={18} />
        检查项
      </h3>
      {canWrite && running && (
        <p className={s.context}>
          执行期间检查项已锁定。请先取消当前执行，再修改检查项。
        </p>
      )}
      {checklist.map((item) => (
        <div className={s.step} key={item.id}>
          <Checkbox
            disabled={!writable || steps.isPending}
            checked={!!item.completed_at}
            onChange={(e) => {
              const completed = e.target.checked;
              steps.mutate(() => api.step(task.id, item.id, { completed }));
            }}
          >
            {item.title}
          </Checkbox>
          {writable && (
            <Popconfirm
              title="删除这项检查？"
              onConfirm={() =>
                steps.mutate(() => api.removeStep(task.id, item.id))
              }
            >
              <Button
                type="text"
                size="small"
                icon={<X size={14} />}
                aria-label={`删除检查项 ${item.title}`}
              />
            </Popconfirm>
          )}
        </div>
      ))}
      {writable ? (
        <Form
          name="step"
          form={form}
          className={s.add}
          onFinish={(values) =>
            steps.mutate(() => api.addStep(task.id, values))
          }
        >
          <Form.Item
            name="title"
            rules={[
              { required: true, whitespace: true, message: '填写可验证的步骤' },
            ]}
          >
            <Input
              aria-label="检查项"
              placeholder="增加一项可验证的步骤"
              maxLength={240}
            />
          </Form.Item>
          <Button
            htmlType="submit"
            icon={<Plus size={15} />}
            loading={steps.isPending}
          >
            添加
          </Button>
        </Form>
      ) : (
        checklist.length === 0 && <p>没有检查项。</p>
      )}
      <Hint error={steps.error} />
      <h3>
        <GitPullRequest size={17} />
        前置任务
      </h3>
      {dependencies.map((dep) => (
        <div key={dep.blocker_id} className={s.step}>
          <Status status={dep.blocker_status} iconOnly />
          <div>
            <Link to={`/projects/${project.id}/tasks/${dep.blocker_id}`}>
              #{dep.blocker_number} {dep.blocker_title}
            </Link>
            {dep.blocker_outcome && (
              <p className={s.outcome}>{dep.blocker_outcome}</p>
            )}
          </div>
          {writable && (
            <Button
              size="small"
              type="text"
              icon={<X size={14} />}
              aria-label="移除依赖"
              onClick={() =>
                deps.mutate(() => api.removeDependency(task.id, dep.blocker_id))
              }
            />
          )}
        </div>
      ))}
      {writable ? (
        <Select<string>
          style={{ width: '100%', marginTop: 12 }}
          aria-label="添加前置任务"
          placeholder="按名称查找前置任务"
          prefix={<Link2 size={15} />}
          showSearch={{ filterOption: false, onSearch: setQ }}
          options={options}
          loading={all.isPending || deps.isPending}
          value={undefined}
          onChange={(id) =>
            deps.mutate(() => api.depend(task.id, { blocker_id: id }))
          }
        />
      ) : (
        dependencies.length === 0 && <p>没有前置任务。</p>
      )}
      <Hint error={deps.error ?? all.error} />
    </div>
  );
}

export function TaskPanel({
  detail,
  back,
  fullscreen,
}: {
  detail: UseQueryResult<Detail, Error>;
  back: string;
  fullscreen: boolean;
}) {
  if (detail.error)
    return (
      <div className={s.panel}>
        <Link to={back}>返回任务板</Link>
        <Hint error={detail.error} />
        <Button onClick={() => void detail.refetch()}>重新加载</Button>
      </div>
    );
  if (!detail.data) return <Loading />;
  return <Panel detail={detail.data} back={back} fullscreen={fullscreen} />;
}

function Panel({
  detail,
  back,
  fullscreen,
}: {
  detail: Detail;
  back: string;
  fullscreen: boolean;
}) {
  const { members, session, isOwner, canWrite } = useWorkspace();
  const { task, requests, check, runs } = detail;
  const timeline = useTimeline(detail);
  const { hash, pathname, search } = useLocation();
  const navigate = useNavigate();
  const tab = taskSection(hash, !!detail.evaluation_source_id);
  const selected = /^#run-([a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12})$/u.exec(
    hash,
  )?.[1];
  const openAttempt = useEffectEvent((id: string) => timeline.showRun(id));
  const historyBusy = Boolean(
    timeline.runs.loading ||
    timeline.activity.loading ||
    timeline.runs.error ||
    timeline.activity.error,
  );
  useEffect(() => {
    if (selected && !historyBusy) openAttempt(selected);
  }, [selected, historyBusy]);
  function openSection(section: string) {
    navigate(
      { pathname, search, hash: section === 'activity' ? '' : '#' + section },
      { replace: true },
    );
  }
  const recent = runs[0];
  const owner = members.find((m) => m.user_id === task.owner_id);
  const pending = requests.filter(
    (r) => r.status === 'open' && r.recipient_id === session.user.id,
  );
  const done = detail.checklist.filter((step) => step.completed_at).length;
  const context = taskContext(task);
  const action = (id?: string) => {
    openSection(id ? 'run-' + id : 'activity');
  };
  return (
    <article className={s.panel} aria-label="任务详情">
      <div className={s.header}>
        <Link
          className={s.back}
          data-full={fullscreen}
          to={back}
          aria-label="返回任务板"
        >
          <ChevronLeft size={16} />
        </Link>
        <span className={s.number}>#{task.number}</span>
        <Status status={task.status} />
        <div className={s.actions}>
          {detail.evaluation_source_id && (
            <Link
              to={`/projects/${task.project_id}/tasks/${detail.evaluation_source_id}#evaluation-${task.id}`}
            >
              查看来源评测
            </Link>
          )}
          <Actions detail={detail} />
        </div>
      </div>
      <h2>{task.title}</h2>
      <div className={s.meta}>
        <span>
          <UserRound size={14} />
          {owner?.email ?? (task.owner_id ? '负责人已离开项目' : '未分配')}
        </span>
        <Priority task={task} />
        {detail.plan && (
          <Link
            to={`/projects/${task.project_id}?view=plans&plan=${detail.plan.id}`}
          >
            {detail.plan.title} / {detail.plan.key}
          </Link>
        )}
        {task.git_commit && (
          <code title={task.git_commit}>{task.git_commit.slice(0, 12)}</code>
        )}
        <WatchButton taskID={task.id} />
        {task.due_at && <span>截止 {date(task.due_at)}</span>}
        {task.eta_at && <span>预计 {date(task.eta_at)}</span>}
        <Tags tags={task.tags} />
      </div>
      {context && context !== task.description && (
        <p className={s.context}>{context}</p>
      )}
      {(task.description || detail.plan?.instructions) && (
        <details
          className={s.brief}
          open={!runs.length && task.status === 'ready'}
        >
          <summary>
            <FileText size={14} />
            要求与验收条件
            <ChevronDown size={14} />
          </summary>
          {detail.plan?.instructions && <p>{detail.plan.instructions}</p>}
          {task.description && <p>{task.description}</p>}
        </details>
      )}
      {!detail.evaluation_source_id && (
        <TaskKnowledge key={task.id} detail={detail} />
      )}
      {recent &&
        (!recent.finished_at ||
          ['failed', 'interrupted', 'cancelled'].includes(recent.state)) && (
          <div className={s.current} data-state={recent.state}>
            <CircleDot size={15} />
            <b>
              {agentLabel(recent.agent)} · {runText[recent.state]}
            </b>
            <span>{recent.summary}</span>
          </div>
        )}
      {canWrite &&
        recent?.state === 'queued' &&
        recent.requested_by === session.user.id &&
        !detail.evaluation_source_id && <QueuedExecutor agent={recent.agent} />}
      {pending.length > 0 && tab !== 'requests' && (
        <div className={s.requests}>
          {pending.map((r) => (
            <Decision
              key={r.id}
              request={r}
              userID={session.user.id}
              manage={isOwner}
            />
          ))}
        </div>
      )}
      {detail.plan && (
        <Suspense fallback={<Loading />}>
          <TaskArchive key={task.id} task={task} />
        </Suspense>
      )}
      <Trace
        history={timeline.runs}
        events={timeline.activity.items}
        selected={selected}
        select={action}
      />
      {check && (
        <EvidenceBar check={check} open={() => openSection('evidence')} />
      )}
      <Tabs
        activeKey={tab}
        onChange={openSection}
        destroyOnHidden
        className={s.tabs}
        tabBarGutter={22}
        items={[
          {
            key: 'activity',
            label: '活动',
            children: (
              <ActivityStream
                detail={detail}
                timeline={timeline}
                selected={selected}
                clear={() => action()}
              />
            ),
          },
          {
            key: 'steps',
            label: `检查与依赖${detail.checklist.length ? ' ' + done + '/' + detail.checklist.length : ''}`,
            children: <Checklist detail={detail} />,
          },
          {
            key: 'requests',
            label: `请求${requests.length ? ' ' + requests.length : ''}`,
            children: requests.length ? (
              <div className={s.requests}>
                {requests.map((r) => (
                  <Decision
                    key={r.id}
                    request={r}
                    userID={session.user.id}
                    manage={isOwner}
                  />
                ))}
              </div>
            ) : (
              <EmptyState
                icon={<MessagesSquare size={24} />}
                title="暂无请求"
                body="决策、评审和答复会保存在这里。"
              />
            ),
          },
          {
            key: 'evidence',
            label: '验收',
            children: (
              <>
                <Evidence
                  task={task}
                  check={check}
                  running={runs.some((r) => r.state === 'running')}
                />
                <Suspense fallback={<Loading />}>
                  <Evaluations detail={detail} />
                </Suspense>
              </>
            ),
          },
          {
            key: 'resources',
            label: '资源',
            children: (
              <Suspense fallback={<Loading />}>
                <Resources
                  task={task}
                  readOnly={!!detail.evaluation_source_id}
                />
              </Suspense>
            ),
          },
        ].filter(
          ({ key }) =>
            !detail.evaluation_source_id ||
            key === 'activity' ||
            key === 'resources',
        )}
      />
    </article>
  );
}
