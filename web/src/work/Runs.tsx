import { Link, useSearchParams } from 'react-router';
import { useInfiniteQuery } from '@tanstack/react-query';
import { Button, Segmented } from 'antd';
import { Activity, Bot, ChevronRight, Clock, ShieldAlert } from 'lucide-react';
import { useWorkspace, useTasks } from './hooks';
import { agentLabel, date, runText, timeSpan, checkText } from './labels';
import { EmptyState, Hint, Loading } from './Shared';
import { ActivityFeed } from './ActivityFeed';
import s from './pages.module.css';

export default function Runs() {
  const { api, session, project } = useWorkspace();
  const [params, setParams] = useSearchParams();
  const value = params.get('view');
  const view = value === 'activity' || value === 'checks' ? value : 'runs';
  const key = ['work', session.user.id, project.id];
  const list = useInfiniteQuery({
    enabled: view === 'runs',
    queryKey: [...key, 'runs'],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) => api.runs({ before: pageParam }),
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
  const tasks = useTasks();
  const taskByID = new Map(
    tasks.data?.pages.flatMap((p) => p.tasks).map((t) => [t.id, t]),
  );
  const label = (id: string) => taskByID.get(id)?.title ?? '查看来源任务';
  const attempts = list.data?.pages.flatMap((p) => p.runs) ?? [];
  const evidence = checks.data?.pages.flatMap((p) => p.checks) ?? [];
  const selected = view === 'runs' ? list : checks;
  const link = (id: string) => `/projects/${project.id}/tasks/${id}`;
  return (
    <main className={s.page}>
      <div className={s.intro}>
        <h2>执行记录</h2>
        <p>
          {view === 'activity'
            ? '查看团队的任务进展、执行轨迹和已记录的决定。'
            : '每次领取工作都会留下独立的执行记录。打开来源任务可以查看交接和验收依据。'}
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
      {view === 'activity' ? (
        <ActivityFeed userID={session.user.id} projectID={project.id} />
      ) : (
        <>
          <Hint error={selected.error ?? tasks.error} />
          {selected.isPending ? (
            <Loading />
          ) : view === 'runs' ? (
            attempts.length ? (
              <section className={s.runList}>
                {attempts.map((r) => (
                  <Link key={r.id} to={link(r.task_id)} className={s.runRow}>
                    <span className={s.runIcon}>
                      <Bot size={21} />
                    </span>
                    <div>
                      <strong>{label(r.task_id)}</strong>
                      <p>{r.summary}</p>
                    </div>
                    <span className={s.state} data-state={r.state}>
                      {runText[r.state]}
                    </span>
                    <div className={s.metrics}>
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
                title="还没有执行记录"
                body="将任务交给本地 Agent，在这里查看执行结果。"
              >
                <Link className={s.reference} to={`/projects/${project.id}`}>
                  打开任务板
                </Link>
              </EmptyState>
            )
          ) : evidence.length ? (
            <section className={s.runList}>
              {evidence.map((c) => (
                <Link className={s.checkRow} key={c.id} to={link(c.task_id)}>
                  <div>
                    <strong>{label(c.task_id)}</strong>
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
