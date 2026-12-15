import { Link, useOutletContext } from 'react-router';
import {
  Inbox as InboxIcon,
  UserRound,
  Target,
  MessageSquareText,
} from 'lucide-react';
import type { Session } from '../client';
import { useInbox } from './hooks';
import { Decision, EmptyState, Hint, Loading, Status } from './Shared';
import s from './pages.module.css';

export default function Inbox() {
  const { session } = useOutletContext<{ session: Session }>();
  const inbox = useInbox(session.user.id);
  const projectName = (id: string) =>
    session.projects.find((p) => p.id === id)?.name ?? id;
  if (inbox.error) return <Hint error={inbox.error} />;
  if (!inbox.data) return <Loading />;
  const { requests, tasks, goals } = inbox.data;
  return (
    <main className={s.page}>
      <div className={s.intro}>
        <h2>需要我处理</h2>
        <p>查看发给你的请求和负责的工作。</p>
      </div>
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
    </main>
  );
}
