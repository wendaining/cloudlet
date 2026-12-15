import { Link, useSearchParams } from 'react-router';
import { useInfiniteQuery } from '@tanstack/react-query';
import { Button, Checkbox, Segmented, Select } from 'antd';
import { Activity, Bot, ChevronRight, Clock, ShieldAlert } from 'lucide-react';
import { useWorkspace } from './hooks';
import { agentLabel, date, runText, timeSpan, checkText } from './labels';
import { EmptyState, Hint, Loading } from './Shared';
import { ActivityFeed } from './ActivityFeed';
import s from './pages.module.css';

export default function Runs() {
  const { api, session, project, members } = useWorkspace();
  const [params, setParams] = useSearchParams();
  const value = params.get('view');
  const view = value === 'activity' || value === 'checks' ? value : 'runs';
  const key = ['work', session.user.id, project.id];
  const active = params.get('active') === 'true';
  const by = params.get('by') ?? undefined;
  const people = new Map(members.map((m) => [m.user_id, m.email]));
  function filter(name: string, value?: string) {
    const next = new URLSearchParams(params);
    if (value) next.set(name, value);
    else next.delete(name);
    setParams(next, { replace: true });
  }
  const list = useInfiniteQuery({
    enabled: view === 'runs',
    queryKey: [...key, 'runs', by, active],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) =>
      api.runs({ before: pageParam, requested_by: by, active_only: active }),
    getNextPageParam: (p) => p.next_before,
    refetchInterval: 4000,
  });
  const checks = useInfiniteQuery({
    enabled: view === 'checks',
    queryKey: [...key, 'review'],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) => api.checks({ before: pageParam, limit: 100 }),
    getNextPageParam: (p) => p.next_before,
    refetchInterval: 10000,
  });
  const attempts =
    list.data?.pages.flatMap((p) =>
      p.runs.map((r) => ({ ...r, source: p.sources[r.task_id] })),
    ) ?? [];
  const evidence =
    checks.data?.pages.flatMap((p) =>
      p.checks.map((c) => ({ ...c, source: p.sources[c.task_id] })),
    ) ?? [];
  const selected = view === 'runs' ? list : checks;
  const link = (id: string) => `/projects/${project.id}/tasks/${id}`;
  return (
    <main className={s.page}>
      <div className={s.intro}>
        <h2>执行记录</h2>
        <p>
          {view === 'activity'
            ? '查看团队的任务进展、执行轨迹和已记录的决定。'
            : view === 'runs'
              ? '按分派人核对当前工作，选择一次执行查看当时的进度和决定。'
              : '查看各项任务最近的验收结果，打开来源任务可核对原始记录。'}
        </p>
      </div>
      <Segmented
        options={[
          { label: '全部执行', value: 'runs' },
          { label: '项目活动', value: 'activity' },
          { label: '站点验收', value: 'checks' },
        ]}
        value={view}
        onChange={(v) => setParams(v === 'runs' ? {} : { view: v })}
      />
      {view === 'runs' && (
        <div className={s.runFilters}>
          <Select
            aria-label="按分派人筛选"
            placeholder="全部分派人"
            allowClear
            value={by}
            options={members.map((m) => ({ label: m.email, value: m.user_id }))}
            onChange={(id) => filter('by', id)}
          />
          <Checkbox
            checked={active}
            onChange={(e) =>
              filter('active', e.target.checked ? 'true' : undefined)
            }
          >
            只看排队和执行中
          </Checkbox>
        </div>
      )}
      {view === 'activity' ? (
        <ActivityFeed userID={session.user.id} projectID={project.id} />
      ) : (
        <>
          <Hint error={selected.error} />
          {selected.isPending ? (
            <Loading />
          ) : view === 'runs' ? (
            attempts.length ? (
              <section className={s.runList}>
                {attempts.map((r) => (
                  <Link
                    key={r.id}
                    to={link(r.task_id) + '#run-' + r.id}
                    className={s.runRow}
                  >
                    <span className={s.runIcon}>
                      <Bot size={21} />
                    </span>
                    <div>
                      <strong>
                        #{r.source.number} {r.source.title}
                      </strong>
                      <p>{r.summary}</p>
                    </div>
                    <span className={s.state} data-state={r.state}>
                      {runText[r.state]}
                    </span>
                    <div className={s.metrics}>
                      <span className={s.requester}>
                        {people.get(r.requested_by) ?? '已离开的成员'}
                      </span>
                      <span>
                        {agentLabel(r.agent)} / 第 {r.attempt} 次
                      </span>
                      <time>{date(r.created_at)}</time>
                    </div>
                    <div className={s.duration}>
                      <Clock size={14} />
                      {r.started_at && r.finished_at
                        ? timeSpan(
                            Date.parse(r.finished_at) -
                              Date.parse(r.started_at),
                          )
                        : r.state === 'running'
                          ? '执行中'
                          : '未执行'}
                    </div>
                    <ChevronRight size={16} />
                  </Link>
                ))}
              </section>
            ) : (
              <EmptyState
                icon={<Activity size={24} />}
                title={by || active ? '没有符合条件的执行' : '还没有执行记录'}
                body={
                  by || active
                    ? '调整分派人或执行状态后再查看。'
                    : '将任务交给本地 Agent，在这里查看执行结果。'
                }
              >
                {by || active ? (
                  <Button onClick={() => setParams({})}>清除筛选</Button>
                ) : (
                  <Link className={s.reference} to={`/projects/${project.id}`}>
                    打开任务板
                  </Link>
                )}
              </EmptyState>
            )
          ) : evidence.length ? (
            <section className={s.runList}>
              {evidence.map((c) => (
                <Link
                  className={s.checkRow}
                  key={c.id}
                  to={link(c.task_id) + '#evidence'}
                >
                  <div>
                    <strong>
                      #{c.source.number} {c.source.title}
                    </strong>
                    <p>
                      {c.host} / HTTP {c.status_code}
                    </p>
                    {!!c.changes.length && <p>{c.changes.join('、')}</p>}
                  </div>
                  <span
                    className={s.state}
                    data-state={
                      c.changes.length
                        ? 'waiting'
                        : c.passed
                          ? 'succeeded'
                          : 'failed'
                    }
                  >
                    {checkText(c)}
                  </span>
                  <time>{date(c.checked_at)}</time>
                  <ChevronRight size={16} />
                </Link>
              ))}
            </section>
          ) : (
            <EmptyState
              icon={<ShieldAlert size={24} />}
              title="没有验收记录"
              body="在任务详情的验收页签选择已发布站点，检查首页内容。"
            />
          )}
          {selected.hasNextPage && (
            <Button
              loading={selected.isFetchingNextPage}
              onClick={() => void selected.fetchNextPage()}
            >
              查看更早的记录
            </Button>
          )}
        </>
      )}
    </main>
  );
}
