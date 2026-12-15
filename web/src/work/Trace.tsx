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
import type { useTimeline } from './history';
import { Button, Form, Input, Tooltip } from 'antd';
import type { Activity, Detail } from './api';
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

type Timeline = ReturnType<typeof useTimeline>;

export function Trace({
  history,
  events,
  selected,
  select,
}: {
  history: Timeline['runs'];
  events: Activity[];
  selected?: string;
  select: (id?: string) => void;
}) {
  const runs = history.items;
  const [now, setNow] = useState(() => Date.now());
  const ticking = runs.some((run) => ['running', 'queued'].includes(run.state));
  useEffect(() => {
    if (!ticking) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [ticking]);
  const timeline = trace(runs, now);
  const previous = (
    <>
      <Hint error={history.error} />
      {history.hasMore && (
        <Button
          type="text"
          size="small"
          loading={history.loading}
          onClick={history.load}
        >
          查看更早的执行
        </Button>
      )}
    </>
  );
  if (!timeline) return previous;
  const { segments, active, idle } = timeline;
  const current = segments.find((t) => t.run.id === selected)?.run;
  const toggle = (id: string) => select(id === selected ? undefined : id);
  const stamps = new Map<string, Activity[]>();
  for (const event of events) {
    if (!event.run_id) continue;
    const items = stamps.get(event.run_id);
    if (items) items.push(event);
    else stamps.set(event.run_id, [event]);
  }
  const start = segments[0].run.started_at!;
  const end = segments[segments.length - 1].run.finished_at;
  return (
    <section className={s.trace} aria-label="执行轨迹">
      <div className={s.title}>
        <Waves size={18} />
        <strong>执行轨迹</strong>
        <span>
          {history.hasMore ? '最近 ' : ''}
          {segments.length} 次执行
        </span>
        {current && <button onClick={() => select(undefined)}>查看全部</button>}
      </div>
      <div className={s.timings}>
        <span>{clock(start)}</span>
        <span>{ticking && end ? '等待中' : end ? clock(end) : '执行中'}</span>
      </div>
      <div className={s.scale}>
        {segments.map(({ run, left, width }) => {
          const ms = runTime(run, now);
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
                onClick={() => toggle(run.id)}
                style={{ left: `${left}%`, width: `${width}%` }}
              >
                {width > 3 && (
                  <span>
                    {run.attempt}
                    {width > 22 ? '  ' + runText[run.state] : ''}
                  </span>
                )}
                {ms > 0 &&
                  stamps.get(run.id)?.map((event) => (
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
      {segments.length > 1 && (
        <div role="group" aria-label="按执行筛选活动" className={s.attempts}>
          {segments.map(({ run }) => (
            <button
              key={run.id}
              type="button"
              data-state={run.state}
              aria-pressed={selected === run.id}
              onClick={() => toggle(run.id)}
            >
              第 {run.attempt} 次<strong>{runText[run.state]}</strong>
              <span>{timeSpan(runTime(run, now))}</span>
            </button>
          ))}
        </div>
      )}
      {previous}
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
  timeline,
  selected,
  clear,
}: {
  detail: Detail;
  timeline: Timeline;
  selected?: string;
  clear: () => void;
}) {
  const { api, canWrite } = useWorkspace();
  const [form] = Form.useForm<{ summary: string }>();
  const { task } = detail;
  const log = useChange(() => form.resetFields());
  const { activity: history, runs } = timeline;
  const events = history.items;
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
          const run = runs.items.find((r) => r.id === event.run_id);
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
      {groups.length === 0 && !history.loading && !history.error && (
        <p className={s.selection}>当前页没有这次执行的活动。</p>
      )}
      {history.hasMore && (
        <Button loading={history.loading} onClick={history.load}>
          查看更早的活动
        </Button>
      )}
    </div>
  );
}
