import { useEffect, useState } from 'react';
import {
  Bot,
  Check,
  ChevronDown,
  Circle,
  Clock3,
  FileBox,
  MessageCircle,
  MessagesSquare,
  Play,
  ShieldCheck,
  Terminal,
  TriangleAlert,
  Waves,
} from 'lucide-react';
import { useInfiniteQuery } from '@tanstack/react-query';
import { Button, Form, Input, Tooltip } from 'antd';
import type { Activity, Detail, Run } from './api';
import {
  agentLabel,
  clock,
  date,
  groupActivity,
  runText,
  runTime,
  timeSpan,
  trace,
} from './labels';
import { useChange, useWorkspace } from './hooks';
import { Hint } from './Shared';
import s from './trace.module.css';

export function Trace({
  runs,
  events,
  selected,
  select,
}: {
  runs: Run[];
  events: Activity[];
  selected?: string;
  select: (id?: string) => void;
}) {
  const [now, setNow] = useState(() => Date.now());
  const ticking = runs.some((run) => ['running', 'queued'].includes(run.state));
  useEffect(() => {
    if (!ticking) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [ticking]);
  const timeline = trace(runs, now);
  if (!timeline) return null;
  const { segments, active, idle } = timeline;
  const current = segments.find((t) => t.run.id === selected)?.run;
  const start = segments[0].run.started_at!;
  const end = segments[segments.length - 1].run.finished_at;
  return (
    <section className={s.trace} aria-label="执行轨迹">
      <div className={s.title}>
        <Waves size={18} />
        <strong>执行轨迹</strong>
        <span>{segments.length} 次执行</span>
        {current && <button onClick={() => select(undefined)}>查看全部</button>}
      </div>
      <div className={s.timings}>
        <span>{clock(start)}</span>
        <span>{ticking && end ? '等待中' : end ? clock(end) : '执行中'}</span>
      </div>
      <div className={s.scale}>
        {segments.map(({ run, left, width }) => {
          const ms = runTime(run, now);
          const stamps = events.filter((e) => e.run_id === run.id);
          return (
            <Tooltip
              key={run.id}
              title={`第 ${run.attempt} 次 · ${run.agent} · ${runText[run.state]} · ${timeSpan(ms)}`}
            >
              <button
                type="button"
                data-state={run.state}
                className={s.segment}
                aria-label={`第 ${run.attempt} 次执行，${runText[run.state]}`}
                aria-pressed={selected === run.id}
                onClick={() => select(run.id === selected ? undefined : run.id)}
                style={{ left: `${left}%`, width: `${width}%` }}
              >
                {width > 3 && (
                  <span>
                    {run.attempt}
                    {width > 22 ? '  ' + runText[run.state] : ''}
                  </span>
                )}
                {ms > 0 &&
                  stamps.map((event) => (
                    <i
                      key={event.id}
                      style={{
                        left:
                          Math.min(
                            99,
                            Math.max(
                              0,
                              (100 *
                                (Date.parse(event.created_at) -
                                  Date.parse(run.started_at!))) /
                                ms,
                            ),
                          ) + '%',
                      }}
                    />
                  ))}
              </button>
            </Tooltip>
          );
        })}
      </div>
      <div className={s.legend}>
        <span>
          <i />
          执行 {timeSpan(active)}
        </span>
        <span>
          <i />
          间隔 {timeSpan(idle)}
        </span>
        {current ? (
          <strong>
            第 {current.attempt} 次 · {runText[current.state]}
          </strong>
        ) : (
          <span>共 {timeSpan(timeline.total)}</span>
        )}
      </div>
    </section>
  );
}

function eventIcon(kind: string) {
  switch (kind) {
    case 'fail':
    case 'run_cancelled':
    case 'run_interrupted':
      return TriangleAlert;
    case 'complete':
    case 'checklist_changed':
      return Check;
    case 'tool':
      return Terminal;
    case 'site_checked':
      return ShieldCheck;
    case 'run_started':
      return Play;
    case 'checkpoint':
    case 'run_queued':
      return Bot;
    case 'artifact':
      return FileBox;
    case 'decision':
    case 'request_answered':
    case 'requested':
      return MessagesSquare;
    case 'comment':
      return MessageCircle;
    case 'wake':
    case 'wait':
      return Clock3;
    default:
      return Circle;
  }
}

export function ActivityStream({
  detail,
  selected,
  clear,
}: {
  detail: Detail;
  selected?: string;
  clear: () => void;
}) {
  const { session, api, project, canWrite } = useWorkspace();
  const [form] = Form.useForm<{ summary: string }>();
  const { task } = detail;
  const log = useChange(() => form.resetFields());
  const history = useInfiniteQuery({
    queryKey: ['work', session.user.id, project.id, 'history', task.id],
    initialPageParam: detail.activity.at(-1)?.id,
    queryFn: ({ pageParam }) =>
      api.activity(task.id, { before: pageParam, limit: 50 }),
    getNextPageParam: (page) => page.next_before,
    enabled: false,
  });
  const events = [
    ...new Map(
      [
        ...detail.activity,
        ...(history.data?.pages.flatMap((p) => p.events) ?? []),
      ].map((e) => [e.id, e]),
    ).values(),
  ];
  const groups = groupActivity(
    events.filter((e) => !selected || e.run_id === selected),
  );
  return (
    <div>
      {canWrite &&
        !detail.evaluation_source_id &&
        task.status !== 'closed' &&
        !selected && (
          <Form
            name="comment"
            form={form}
            className={s.comment}
            onFinish={(v) => log.mutate(() => api.log(task.id, v))}
          >
            <Form.Item
              name="summary"
              rules={[
                { required: true, whitespace: true, message: '填写进展说明' },
              ]}
            >
              <Input
                placeholder="补充进展或验收证据"
                aria-label="活动内容"
                maxLength={500}
                prefix={<MessageCircle size={15} />}
              />
            </Form.Item>
            <Button htmlType="submit" loading={log.isPending}>
              记录
            </Button>
          </Form>
        )}
      <Hint error={log.error ?? history.error} />
      {selected && (
        <div className={s.selection}>
          仅看所选执行的活动 <button onClick={clear}>显示全部</button>
        </div>
      )}
      <ol className={s.events}>
        {groups.map((group) => {
          const event = group[0];
          const Icon = eventIcon(event.kind);
          const run = detail.runs.find((r) => r.id === event.run_id);
          const lines = group.length > 1;
          const actor = run
            ? agentLabel(run.agent) + ' / ' + run.attempt
            : (event.actor_email ?? 'Cloudlet');
          const more =
            lines || (event.detail && event.detail !== event.summary);
          const label = lines ? `${group.length} 条执行记录` : event.summary;
          const content = (
            <>
              <strong>{label}</strong>
              {more && <ChevronDown size={14} />}
            </>
          );
          return (
            <li key={event.id} className={s.event} data-kind={event.kind}>
              <span className={s.node}>
                <Icon size={event.kind === 'created' ? 10 : 14} />
              </span>
              <div>
                {more ? (
                  <details open={event.kind === 'artifact'}>
                    <summary>{content}</summary>
                    {lines ? (
                      group.map((e) => (
                        <p key={e.id} className={s.tool}>
                          <time>{clock(e.created_at)}</time>
                          {e.summary}
                        </p>
                      ))
                    ) : (
                      <pre>{event.detail}</pre>
                    )}
                  </details>
                ) : (
                  content
                )}
                <p className={s.actor}>
                  <span>{actor}</span>
                  <time title={date(event.created_at)}>
                    {clock(event.created_at)}
                  </time>
                </p>
              </div>
            </li>
          );
        })}
      </ol>
      {groups.length === 0 && (
        <p className={s.selection}>当前页没有这次执行的活动。</p>
      )}
      {(!history.data ? detail.activity.length >= 50 : history.hasNextPage) && (
        <Button
          loading={history.isFetching}
          onClick={() => void history.fetchNextPage()}
        >
          查看更早的活动
        </Button>
      )}
    </div>
  );
}
