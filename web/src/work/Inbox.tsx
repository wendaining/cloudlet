import {
  Link,
  Navigate,
  useOutletContext,
  useSearchParams,
} from 'react-router';
import { Segmented } from 'antd';
import {
  Inbox as InboxIcon,
  UserRound,
  Target,
  MessageSquareText,
} from 'lucide-react';
import type { Session } from '../client';
import { useInbox } from './hooks';
import { Decision, EmptyState, Hint, Loading, Status } from './Shared';
import { ActivityFeed, WatchList, RequestHistory } from './ActivityFeed';
import s from './pages.module.css';

const inboxSections = {
  open: ['需要我处理', '查看发给你的请求和负责的工作。'],
  updates: [
    '关注更新',
    '查看关注后产生的任务活动，逐条工具日志保留在执行轨迹中。',
  ],
  history: ['已处理请求', '查看发给你或由你处理的答复与撤回记录。'],
  watches: [
    '我关注的任务',
    '管理各项目中的关注任务。停止关注会移除该任务的个人更新。',
  ],
};

export default function Inbox() {
  const { session } = useOutletContext<{ session: Session }>();
  const inbox = useInbox(session.user.id);
  const [params, setParams] = useSearchParams();
  const value = params.get('view');
  const view =
    value === 'updates' || value === 'history' || value === 'watches'
      ? value
      : 'open';
  const projectName = (id: string) =>
    session.projects.find((p) => p.id === id)?.name ?? id;
  if (inbox.error) return <Hint error={inbox.error} />;
  if (!inbox.data || (!value && !inbox.isFetchedAfterMount)) return <Loading />;
  const { requests, tasks, goals, unread_updates: unread } = inbox.data;
  if (!value) {
    const initial = !requests.length && unread > 0 ? 'updates' : 'open';
    return <Navigate replace to={`?view=${initial}`} />;
  }
  return (
    <main className={s.page}>
      <div className={s.intro}>
        <h2>{inboxSections[view][0]}</h2>
        <p>{inboxSections[view][1]}</p>
      </div>
      <Segmented
        aria-label="收件箱分类"
        value={view}
        onChange={(v) => setParams({ view: v })}
        options={[
          { label: '待处理', value: 'open' },
          { label: unread ? `更新 ${unread}` : '更新', value: 'updates' },
          { label: '已处理', value: 'history' },
          { label: '已关注', value: 'watches' },
        ]}
      />
      {view === 'updates' ? (
        <ActivityFeed userID={session.user.id} />
      ) : view === 'history' ? (
        <RequestHistory userID={session.user.id} />
      ) : view === 'watches' ? (
        <WatchList userID={session.user.id} />
      ) : (
        <div className={s.inbox}>
          <section>
            <h3>
              <MessageSquareText size={18} />
              待答复<span>{requests.length}</span>
            </h3>
            {!requests.length ? (
              <EmptyState
                icon={<InboxIcon size={24} />}
                title="没有待答复的请求"
                body="当 Agent 需要你做决定时，问题和选项会出现在这里。"
              />
            ) : (
              requests.map((r) => (
                <article key={r.request.id} className={s.incoming}>
                  <Link
                    className={s.reference}
                    to={`/projects/${r.request.project_id}/tasks/${r.request.task_id}`}
                  >
                    {r.project_name} / #{r.task_number} {r.task_title}
                  </Link>
                  <Decision request={r.request} userID={session.user.id} />
                </article>
              ))
            )}
          </section>
          <aside>
            <h3>
              <UserRound size={18} />
              我负责的任务<span>{tasks.length}</span>
            </h3>
            {!tasks.length && <p>没有进行中的任务。</p>}
            {tasks.map((t) => (
              <Link
                className={s.inboxRow}
                key={t.id}
                to={`/projects/${t.project_id}/tasks/${t.id}`}
              >
                <Status status={t.status} iconOnly />
                <div>
                  <strong>{t.title}</strong>
                  <span>
                    {projectName(t.project_id)} / #{t.number}
                  </span>
                </div>
              </Link>
            ))}
            <h3>
              <Target size={18} />
              活跃目标<span>{goals.length}</span>
            </h3>
            {!goals.length && <p>没有活跃目标。</p>}
            {goals.map((g) => (
              <Link
                key={g.id}
                className={s.inboxRow}
                to={`/projects/${g.project_id}/goals/${g.id}`}
              >
                <div>
                  <strong>{g.title}</strong>
                  <span>
                    {g.completed_task_count} / {g.task_count} 项任务完成
                  </span>
                </div>
              </Link>
            ))}
          </aside>
        </div>
      )}
    </main>
  );
}
