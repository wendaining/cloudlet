import { useSearchParams } from 'react-router';
import { useQuery } from '@tanstack/react-query';
import { Button, Checkbox, Input, Segmented } from 'antd';
import {
  Activity,
  Box,
  ChevronDown,
  Cpu,
  ExternalLink,
  RefreshCw,
  Search,
  TriangleAlert,
} from 'lucide-react';
import { useWorkspace } from '../work/hooks';
import { WorkerHistory } from './WorkerHistory';
import { EmptyState, Hint, Loading } from '../work/Shared';
import { date } from '../work/labels';
import { outcomeLabels, phaseLabels } from '../OperationList.filters';
import {
  activeID,
  address,
  getResources,
  imageName,
  isWorker,
  operationLabel,
  stateLabel,
  warning,
  type Resource,
} from './status';
import s from './resources.module.css';

function State({ value }: { value: string }) {
  return (
    <span className={s.state} data-value={value}>
      {stateLabel[value] ?? value}
    </span>
  );
}

function ResourceDetail({ item }: { item: Resource }) {
  const worker = isWorker(item);
  const issue = warning(item);
  return (
    <div className={s.body} aria-label="资源详情">
      {issue && (
        <p className={s.problem}>
          <TriangleAlert size={16} />
          {issue} · 目标为{stateLabel[item.desired_state] ?? item.desired_state}
          ，当前{stateLabel[item.actual_state] ?? item.actual_state}
        </p>
      )}
      {item.failure && <p className={s.problem}>{item.failure}</p>}
      <dl className={s.facts}>
        <dt>资源编号</dt>
        <dd>
          <code>{item.id}</code>
        </dd>
        <dt>{worker ? '活动版本' : '活动执行'}</dt>
        <dd>
          <code>{activeID(item) ?? '无'}</code>
        </dd>
        <dt>服务地址</dt>
        <dd>
          {item.gateway_url ? (
            <a
              className={s.gateway}
              href={item.gateway_url}
              target="_blank"
              rel="noreferrer"
            >
              <code>{address(item)}</code> <ExternalLink size={14} />{' '}
            </a>
          ) : (
            <code>{address(item)}</code>
          )}
        </dd>
        <dt>执行记录</dt>
        <dd>{stateLabel[item.execution_state] ?? item.execution_state}</dd>
        <dt>最近操作</dt>
        <dd>
          {item.operation_action} ·{' '}
          {item.operation_outcome === 'in_progress' &&
            (phaseLabels[item.operation_phase] ?? item.operation_phase) + ' · '}
          {outcomeLabels[item.operation_outcome] ?? item.operation_outcome}
        </dd>
        <dt>操作编号</dt>
        <dd>
          <code>{item.operation_id}</code>
        </dd>
        <dt>创建时间</dt>
        <dd>{date(item.created_at)}</dd>
      </dl>
      {!worker && (
        <section className={s.image} aria-label="容器镜像">
          <h4>
            <Box size={16} />
            容器镜像
          </h4>
          <code>{imageName(item.image, item.image_digest)}</code>
          <dl className={s.facts}>
            <dt>镜像摘要</dt>
            <dd>
              <code>{item.image_digest}</code>
            </dd>
            <dt>执行序号</dt>
            <dd>第 {item.generation} 次</dd>
            <dt>服务端点</dt>
            <dd>
              <code>{item.gateway_url ?? '未发布'}</code>
            </dd>
            {!item.active_execution_id && (
              <>
                <dt>最近执行</dt>
                <dd>
                  <code>{item.execution_id}</code>
                </dd>
              </>
            )}
          </dl>
        </section>
      )}
      {worker && item.replicas.length > 0 && (
        <section className={s.replicas}>
          <h4>执行副本</h4>
          {item.replicas.map((replica) => (
            <div key={replica.execution_id}>
              <span>第 {replica.generation} 次</span>
              <code>{replica.execution_id.slice(0, 12)}</code>
              <State value={replica.actual_state} />
            </div>
          ))}
        </section>
      )}
      {worker && <WorkerHistory worker={item} />}
    </div>
  );
}

export function ResourceList() {
  const { session, project } = useWorkspace();
  const [params, setParams] = useSearchParams();
  const kind = params.get('kind') ?? 'all';
  const search = params.get('q') ?? '';
  const filter = params.get('attention') === 'true';
  const selected = params.get('id');
  const query = useQuery({
    queryKey: ['resources', session.user.id, project.id],
    queryFn: () => getResources(project.id),
    refetchInterval: 10000,
  });
  function change(field: string, value?: string) {
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        if (field !== 'id') next.delete('id');
        if (value) next.set(field, value);
        else next.delete(field);
        return next;
      },
      { replace: field !== 'id' },
    );
  }
  const all: Resource[] = query.data
    ? [...query.data.workers, ...query.data.containers]
    : [];
  const list = all.filter((item) => {
    if (kind !== 'all' && kind !== (isWorker(item) ? 'worker' : 'container'))
      return false;
    if (filter && !warning(item)) return false;
    return [item.name, item.id, address(item), activeID(item) ?? ''].some(
      (text) => text.toLowerCase().includes(search.trim().toLowerCase()),
    );
  });
  const problems = all.filter(warning).length;
  return (
    <section className={s.page} aria-label="运行资源">
      <div className={s.top}>
        <div>
          <h3>运行资源</h3>
          {query.data && (
            <p aria-live="polite">
              {all.length} 项资源 · {problems} 项需要检查 ·{' '}
              {date(query.data.observed_at)} 观测
            </p>
          )}
        </div>
        <Button
          icon={<RefreshCw size={15} />}
          loading={query.isFetching}
          onClick={() => void query.refetch()}
        >
          刷新状态
        </Button>
      </div>
      <Hint error={query.error} />
      {query.isPending ? (
        <Loading />
      ) : (
        query.data && (
          <>
            <div className={s.filters}>
              <Segmented
                aria-label="资源类型"
                value={kind}
                options={[
                  { label: '全部', value: 'all' },
                  { label: 'Worker', value: 'worker' },
                  { label: '容器', value: 'container' },
                ]}
                onChange={(v) => change('kind', v === 'all' ? undefined : v)}
              />
              <Checkbox
                checked={filter}
                onChange={(e) =>
                  change('attention', e.target.checked ? 'true' : undefined)
                }
              >
                只看异常
              </Checkbox>
              <Input
                allowClear
                aria-label="搜索运行资源"
                placeholder="名称、地址或编号"
                value={search}
                onChange={(e) => change('q', e.target.value)}
                prefix={<Search size={15} />}
              />
            </div>
            {selected && !list.some((r) => r.id === selected) && (
              <p className={s.problem}>所选资源已不在当前列表中。</p>
            )}
            {list.length === 0 ? (
              <EmptyState
                icon={<Activity size={22} />}
                title={all.length ? '没有符合条件的资源' : '还没有运行资源'}
                body={
                  all.length
                    ? '调整类型、搜索内容或状态筛选。'
                    : '项目发布 Worker 或启动容器后，可以在这里核对实际运行状态。'
                }
              >
                {(filter || kind !== 'all' || search) && (
                  <Button onClick={() => setParams({})}>清除筛选</Button>
                )}
              </EmptyState>
            ) : (
              <div className={s.table}>
                <div className={s.columns} aria-hidden="true">
                  <span>服务</span>
                  <span>活动版本 / 执行</span>
                  <span>目标状态</span>
                  <span>实际状态</span>
                  <span>最近操作</span>
                </div>
                {list.map((item) => {
                  const expanded = item.id === selected;
                  const worker = isWorker(item);
                  const problem = warning(item);
                  const Icon = worker ? Cpu : Box;
                  const action = item.operation_action.split(':')[0];
                  return (
                    <article
                      className={s.row}
                      key={item.id}
                      data-open={expanded}
                      aria-label={item.name}
                    >
                      <button
                        type="button"
                        className={s.summary}
                        aria-expanded={expanded}
                        onClick={() =>
                          change('id', expanded ? undefined : item.id)
                        }
                      >
                        <span className={s.identity}>
                          <span className={s.icon} data-worker={worker}>
                            <Icon size={19} />
                          </span>
                          <span>
                            <strong>{item.name}</strong>
                            <small>
                              {worker ? 'Worker' : '容器'} · {address(item)}
                            </small>
                            {!worker && (
                              <small
                                className={s.imageLabel}
                                title={item.image}
                              >
                                {imageName(item.image, item.image_digest)}
                              </small>
                            )}
                          </span>
                        </span>
                        <span className={s.code}>
                          <small>{worker ? '活动版本' : '活动执行'}</small>
                          <code>{activeID(item)?.slice(0, 10) ?? '无'}</code>
                        </span>
                        <span>
                          <small>目标状态</small>
                          <State value={item.desired_state} />
                        </span>
                        <span data-warning={!!problem}>
                          <small>实际状态</small>
                          <State value={item.actual_state} />
                          {worker && item.desired_replicas > 0 && (
                            <em>
                              {item.running_replicas} / {item.desired_replicas}{' '}
                              个副本
                            </em>
                          )}
                        </span>
                        <span className={s.action}>
                          <small>最近操作</small>
                          {operationLabel[action] ?? action}
                          <em data-outcome={item.operation_outcome}>
                            {outcomeLabels[item.operation_outcome] ??
                              item.operation_outcome}
                          </em>
                        </span>
                        <ChevronDown className={s.chevron} size={16} />
                      </button>
                      {expanded && <ResourceDetail item={item} />}
                    </article>
                  );
                })}
              </div>
            )}
          </>
        )
      )}
    </section>
  );
}
