import { useInfiniteQuery } from '@tanstack/react-query';
import { Button } from 'antd';
import { ChevronDown, History } from 'lucide-react';
import { client } from '../client';
import { useWorkspace } from '../work/hooks';
import { date } from '../work/labels';
import { Hint, Loading } from '../work/Shared';
import { stateLabel, type Worker } from './status';
import s from './resources.module.css';

export function WorkerHistory({ worker }: { worker: Worker }) {
  const { session, project } = useWorkspace();
  const query = useInfiniteQuery({
    queryKey: [
      'worker-versions',
      session.user.id,
      project.id,
      worker.id,
      worker.active_deployment_id,
      worker.latest_deployment_id,
      worker.operation_id,
      worker.operation_outcome,
    ],
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam }) => {
      const { data, error, response } = await client.GET(
        '/api/v1/projects/{projectID}/workers/{name}/deployments',
        {
          params: {
            path: { projectID: project.id, name: worker.name },
            query: { cursor: pageParam, limit: 10 },
          },
        },
      );
      if (error) throw new Error(error.message);
      if (
        !data ||
        data.deployments.some(
          (d) => d.project_id !== project.id || d.worker_id !== worker.id,
        )
      )
        throw new Error(`无法核对部署记录，HTTP ${response.status}`);
      return data;
    },
    getNextPageParam: (page) => page.next_cursor,
  });
  if (query.isPending) return <Loading />;
  const versions = query.data?.pages.flatMap((page) => page.deployments) ?? [];
  return (
    <section className={s.history} aria-label="部署历史">
      <h4>
        <History size={16} />
        部署历史
      </h4>
      <Hint error={query.error} />
      {worker.last_exit && (
        <p className={s.problem}>
          最近退出 · {worker.last_exit.reason}{' '}
          {worker.last_exit.exit_code !== undefined &&
            ` · 退出码 ${worker.last_exit.exit_code}`}{' '}
          · {date(worker.last_exit.observed_at)}
        </p>
      )}
      {versions.map((item) => {
        const active = item.id === query.data?.pages[0].active_deployment_id;
        return (
          <details key={item.id} className={s.version}>
            <summary>
              <span data-active={active}>
                {active ? '当前版本' : (stateLabel[item.state] ?? item.state)}
              </span>
              <code>{item.id.slice(0, 12)}</code>
              <time>{date(item.created_at)}</time>
              <ChevronDown size={16} />
            </summary>
            <dl className={s.facts}>
              <dt>版本编号</dt>
              <dd>
                <code>{item.id}</code>
              </dd>
              <dt>运行环境</dt>
              <dd>
                workerd {item.runtime_version} · {item.cpu_millis / 1000} 核 ·{' '}
                {item.memory_bytes / 1048576} MiB
              </dd>
              <dt>模块入口</dt>
              <dd>
                <code>{item.entry}</code>
              </dd>
              <dt>产物摘要</dt>
              <dd>
                <code>{item.artifact_digest}</code>
              </dd>
              <dt>配置摘要</dt>
              <dd>
                <code>{item.config_digest}</code>
              </dd>
              {item.failure && (
                <>
                  <dt>失败原因</dt>
                  <dd>{item.failure}</dd>
                </>
              )}
            </dl>
          </details>
        );
      })}
      {query.hasNextPage && (
        <Button
          onClick={() => void query.fetchNextPage()}
          loading={query.isFetchingNextPage}
          type="text"
        >
          加载更早的版本
        </Button>
      )}
    </section>
  );
}
