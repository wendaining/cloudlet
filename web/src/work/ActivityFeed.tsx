import { useState } from 'react';
import { Link } from 'react-router';
import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { Button, Checkbox } from 'antd';
import {
  Bell,
  BellOff,
  Check,
  CheckCheck,
  History,
  ListTree,
  MessagesSquare,
  Terminal,
} from 'lucide-react';
import {
  boardAPI,
  changeWatch,
  inboxHistory,
  watchedUpdates,
  watches,
  type Schema,
} from './api';
import { useChange, useWorkspace } from './hooks';
import { Decision, EmptyState, Hint, Loading } from './Shared';
import { date } from './labels';
import s from './activity.module.css';

function taskLink(projectID: string, taskID: string) {
  return `/projects/${projectID}/tasks/${taskID}`;
}

export function WatchButton({ taskID }: { taskID: string }) {
  const { session, api, project } = useWorkspace();
  const state = useQuery({
    queryKey: ['work', session.user.id, project.id, 'watch', taskID],
    queryFn: () => api.watch(taskID),
    refetchInterval: 12000,
  });
  const update = useChange();
  const active = state.data?.watching;
  return (
    <>
      <button
        type="button"
        className={s.watch}
        aria-pressed={!!active}
        aria-label={active ? '停止关注' : '关注任务'}
        title={
          active ? '停止关注并移除个人更新' : '在收件箱查看这项任务的新活动'
        }
        disabled={!state.data || !!state.error || update.isPending}
        onClick={() =>
          update.mutate(() =>
            changeWatch(project.id, taskID, {
              action: active ? 'unwatch' : 'watch',
            }),
          )
        }
      >
        {active ? <Check size={14} /> : <Bell size={14} />}
        {active ? '已关注' : '关注任务'}
      </button>
      <Hint error={state.error ?? update.error} />
    </>
  );
}

type Page = {
  hasNextPage: boolean;
  isFetchingNextPage: boolean;
  fetchNextPage: () => Promise<unknown>;
};
function More({ query }: { query: Page }) {
  return query.hasNextPage ? (
    <Button
      type="text"
      loading={query.isFetchingNextPage}
      onClick={() => void query.fetchNextPage()}
    >
      加载更多
    </Button>
  ) : null;
}

export function WatchList({ userID }: { userID: string }) {
  const update = useChange();
  const list = useInfiniteQuery({
    queryKey: ['work', userID, 'watches'],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) => watches(pageParam),
    getNextPageParam: (page) => page.next_before,
    refetchInterval: 10000,
    gcTime: 0,
  });
  if (list.error) return <Hint error={list.error} />;
  if (list.isPending) return <Loading />;
  const items = list.data.pages.flatMap((page) => page.watches);
  if (!items.length)
    return (
      <EmptyState
        icon={<Bell size={22} />}
        title="尚未关注任务"
        body="在任务详情中选择关注任务，就能收到后续更新。"
      />
    );
  return (
    <section className={s.list} aria-label="关注任务列表">
      <Hint error={update.error} />
      {items.map((item) => (
        <article className={s.subscribed} key={item.task_id}>
          <Link to={taskLink(item.project_id, item.task_id)}>
            <strong>{item.task_title}</strong>
            <p>
              {item.project_name} / #{item.task_number}{' '}
              {item.subscribed_at && ` · ${date(item.subscribed_at)} 开始关注`}
            </p>
          </Link>
          {item.unread_count > 0 && (
            <span className={s.unread}>{item.unread_count} 条未读</span>
          )}
          <Button
            icon={<BellOff size={14} />}
            size="small"
            type="text"
            disabled={update.isPending}
            onClick={() =>
              update.mutate(() =>
                changeWatch(item.project_id, item.task_id, {
                  action: 'unwatch',
                }),
              )
            }
          >
            停止关注
          </Button>
        </article>
      ))}
      <More query={list} />
    </section>
  );
}

export function RequestHistory({ userID }: { userID: string }) {
  const list = useInfiniteQuery({
    queryKey: ['work', userID, 'request-history'],
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam }) => inboxHistory(pageParam),
    getNextPageParam: (page) => page.next_before,
    refetchInterval: 15000,
    gcTime: 0,
  });
  if (list.error) return <Hint error={list.error} />;
  if (list.isPending) return <Loading />;
  const items = list.data.pages.flatMap((page) => page.requests);
  if (!items.length)
    return (
      <EmptyState icon={<History size={22} />} title="还没有已处理的请求" />
    );
  return (
    <section className={s.list} aria-label="已处理记录">
      {items.map((item) => (
        <article className={s.history} key={item.request.id}>
          <div className={s.source}>
            <Link
              to={
                taskLink(item.request.project_id, item.request.task_id) +
                '#requests'
              }
            >
              {item.project_name} / #{item.task_number} {item.task_title}
            </Link>
            <span>{item.requester_email} 发起</span>
            {item.request.resolved_at && (
              <time dateTime={item.request.resolved_at}>
                {date(item.request.resolved_at)} 处理
              </time>
            )}
          </div>
          <Decision request={item.request} userID={userID} />
        </article>
      ))}
      <More query={list} />
    </section>
  );
}

function FeedRow({
  item,
  personal,
}: {
  item: Schema['WorkFeedItem'];
  personal: boolean;
}) {
  const { event } = item;
  const update = useChange();
  const request = [
    'request_answered',
    'request_withdrawn',
    'requested',
    'decision',
    'status_changed',
    'submit_review',
    'decision_resolved',
  ].includes(event.kind);
  const Icon = request ? MessagesSquare : event.run_id ? Terminal : ListTree;
  return (
    <article className={s.row} data-unread={item.unread}>
      <span className={s.marker}>
        <Icon size={16} />
      </span>
      <div className={s.copy}>
        <div className={s.source}>
          <Link
            to={
              taskLink(event.project_id, event.task_id) +
              (request ? '#requests' : '')
            }
          >
            {personal && item.project_name + ' / '}#{item.task_number}{' '}
            {item.task_title}
          </Link>
          <span>{event.actor_email ?? 'Cloudlet'}</span>
          <time dateTime={event.created_at}>{date(event.created_at)}</time>
        </div>
        <strong>{event.summary}</strong>
        {event.detail && event.detail !== event.summary && (
          <details
            open={
              event.kind === 'request_answered' ||
              event.kind === 'request_withdrawn'
            }
          >
            <summary>查看内容</summary>
            <p>{event.detail}</p>
          </details>
        )}
        {item.unread && (
          <Button
            className={s.read}
            icon={<CheckCheck size={15} />}
            type="text"
            size="small"
            loading={update.isPending}
            title="将本任务截至这条活动的更新标记为已读"
            onClick={() =>
              update.mutate(() =>
                changeWatch(event.project_id, event.task_id, {
                  action: 'read',
                  through_event_id: event.id,
                }),
              )
            }
          >
            标记已读
          </Button>
        )}
        <Hint error={update.error} />
      </div>
    </article>
  );
}

export function ActivityFeed({
  userID,
  projectID,
}: {
  userID: string;
  projectID?: string;
}) {
  const [filtered, filter] = useState(false);
  const list = useInfiniteQuery({
    queryKey: ['work', userID, 'activity-feed', projectID, filtered],
    initialPageParam: undefined as number | undefined,
    queryFn: ({ pageParam }) =>
      projectID
        ? boardAPI(projectID).projectActivity(pageParam, filtered)
        : watchedUpdates(pageParam, filtered),
    getNextPageParam: (page) => page.next_before,
    refetchInterval: 8000,
    gcTime: 0,
  });
  const items = list.data?.pages.flatMap((page) => page.items) ?? [];
  return (
    <section
      className={s.list}
      aria-label={projectID ? '项目活动列表' : '关注更新列表'}
    >
      <div className={s.options}>
        <Checkbox checked={filtered} onChange={(e) => filter(e.target.checked)}>
          {projectID ? '只看请求与决策' : '只看未读'}
        </Checkbox>
        <Button
          type="text"
          size="small"
          loading={list.isFetching}
          onClick={() => void list.refetch()}
        >
          刷新活动
        </Button>
      </div>
      {list.error ? (
        <Hint error={list.error} />
      ) : list.isPending ? (
        <Loading />
      ) : items.length ? (
        items.map((item) => (
          <FeedRow key={item.event.id} item={item} personal={!projectID} />
        ))
      ) : (
        <EmptyState
          icon={projectID ? <ListTree size={22} /> : <Bell size={22} />}
          title={
            projectID
              ? filtered
                ? '暂无请求或决策'
                : '还没有项目活动'
              : filtered
                ? '没有未读更新'
                : '暂无关注更新'
          }
          body={
            !projectID && !filtered
              ? '关注任务后，新活动会显示在这里。'
              : undefined
          }
        />
      )}
      <More query={list} />
    </section>
  );
}
