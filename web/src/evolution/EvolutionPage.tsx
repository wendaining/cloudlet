import { Fragment, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Button, Popconfirm, Select } from 'antd';
import {
  BookOpen,
  GitFork,
  ListTree,
  Plus,
  RefreshCw,
  Trash2,
} from 'lucide-react';
import { useSearchParams } from 'react-router';
import { useWorkspace } from '../work/hooks';
import { date } from '../work/labels';
import { EmptyState, Hint, Loading } from '../work/Shared';
import {
  cleanupEvolutionCheckouts,
  getEvolutionRun,
  listEvolutionRuns,
  type EvolutionRunSummary,
} from './evolution.client';
import { CreateAnalysis, Guide } from './EvolutionSection';
import {
  buildDualTrackModel,
  runStatusLabel,
  sourceLabel,
} from './evolution.rules';
import { DualTrackGraph } from './DualTrackGraph';
import s from './evolution.module.css';

function RunMeta({ run }: { run: EvolutionRunSummary }) {
  const { session, project, canWrite } = useWorkspace();
  const cache = useQueryClient();
  const cleanup = useMutation({
    mutationFn: () => cleanupEvolutionCheckouts(project.id, run.id),
    onSuccess: () =>
      cache.invalidateQueries({
        queryKey: ['evolution', session.user.id, project.id],
      }),
  });
  const count = run.active_checkout_count;
  return (
    <header className={s.meta} data-testid="evolution-run-meta">
      <h2>{run.title}</h2>
      <div className={s.byline}>
        <span className={s.status} data-status={run.status}>
          {runStatusLabel(run.status)}
        </span>
        <span>{sourceLabel(run.source)} 创建</span>
        <span>
          更新于 <time dateTime={run.updated_at}>{date(run.updated_at)}</time>
        </span>
        <span className={s.repo} title={run.repo_url}>
          <GitFork size={14} />
          {run.repo_url}
        </span>
      </div>
      {(run.summary || run.feature_query) && (
        <p className={s.summary}>{run.summary || run.feature_query}</p>
      )}
      {run.summary && run.feature_query && (
        <details className={s.brief}>
          <summary>原始要求</summary>
          <p>{run.feature_query}</p>
        </details>
      )}
      {(count > 0 ||
        cleanup.isPending ||
        cleanup.isSuccess ||
        cleanup.error) && (
        <div className={s.storage}>
          {count > 0 && <span>保留了 {count} 个临时工作区</span>}
          {canWrite && count > 0 && (
            <Popconfirm
              title="清理该分析的临时工作区？"
              description="演化图和验证记录会保留。"
              okText="确认清理"
              cancelText="取消"
              onConfirm={() => cleanup.mutate()}
            >
              <Button
                type="text"
                icon={<Trash2 size={14} />}
                size="small"
                loading={cleanup.isPending}
              >
                清理工作区
              </Button>
            </Popconfirm>
          )}
          {cleanup.isSuccess && count === 0 && (
            <span role="status">已清理 {cleanup.data} 个临时工作区</span>
          )}
          <Hint error={cleanup.error} />
        </div>
      )}
    </header>
  );
}

export default function EvolutionPage() {
  const { session, project, canWrite } = useWorkspace();
  const [params, setParams] = useSearchParams();
  const cache = useQueryClient();
  const key = ['evolution', session.user.id, project.id];
  const [creating, setCreating] = useState(false);
  const [guide, setGuide] = useState<{ run?: EvolutionRunSummary }>();
  const runs = useQuery({
    queryKey: [...key, 'runs'],
    queryFn: () => listEvolutionRuns(project.id),
    refetchInterval: 10000,
  });
  const runID = params.get('run') ?? runs.data?.[0]?.id;
  const detail = useQuery({
    queryKey: [...key, 'detail', runID],
    queryFn: async () => {
      if (!runID) throw new Error('缺少分析编号');
      const record = await getEvolutionRun(project.id, runID);
      return { record, model: buildDualTrackModel(record) };
    },
    enabled: !!runID,
    refetchInterval: (query) =>
      query.state.error
        ? false
        : query.state.data?.record.run.status === 'in_progress'
          ? 4000
          : 12000,
  });
  const run = detail.data?.record.run;
  const open = (id: string) => setParams({ run: id });
  const onCreated = (created: EvolutionRunSummary) => {
    setCreating(false);
    open(created.id);
    setGuide({ run: created });
    void cache.invalidateQueries({ queryKey: [...key, 'runs'] });
  };
  const refresh = () => void cache.invalidateQueries({ queryKey: key });
  return (
    <main className={s.page}>
      <div className={s.bar}>
        <Select
          aria-label="选择分析记录"
          data-testid="evolution-run-select"
          className={s.picker}
          prefix={<ListTree size={16} />}
          showSearch={{ optionFilterProp: 'label' }}
          loading={runs.isPending}
          disabled={!runs.data?.length}
          placeholder="选择分析记录"
          value={runs.data?.some((r) => r.id === runID) ? runID : undefined}
          onChange={open}
          options={runs.data?.map((r) => ({
            label: r.title,
            value: r.id,
            run: r,
          }))}
          optionRender={({ data: { run: r } }) => (
            <div className={s.option}>
              <strong>{r.title}</strong>
              <small>
                {sourceLabel(r.source)} · {r.stage_count} 个阶段 ·{' '}
                {r.commit_count} 次提交 · {date(r.created_at)}
              </small>
            </div>
          )}
        />
        <Button
          aria-label="刷新分析"
          title="刷新分析"
          icon={<RefreshCw size={15} />}
          onClick={refresh}
          loading={runs.isPending}
        />
        <div className={s.actions}>
          <Button
            icon={<BookOpen size={15} />}
            onClick={() => setGuide({ run })}
          >
            MCP 指引
          </Button>
          {canWrite && (
            <Button
              type="primary"
              icon={<Plus size={16} />}
              onClick={() => setCreating(true)}
            >
              新建分析
            </Button>
          )}
        </div>
      </div>
      <Hint error={runs.error} />
      {runID ? (
        <>
          <Hint error={detail.error} />
          {detail.isPending ? (
            <Loading />
          ) : detail.data && run ? (
            <Fragment key={run.id}>
              <RunMeta run={run} />
              <DualTrackGraph
                detail={detail.data.record}
                model={detail.data.model}
              />
            </Fragment>
          ) : (
            <Button onClick={() => setParams({})}>返回最新记录</Button>
          )}
        </>
      ) : runs.isPending ? (
        <Loading />
      ) : (
        !runs.error && (
          <EmptyState
            icon={<GitFork size={24} />}
            title="这里还没有分析记录"
            body={
              canWrite
                ? '新建分析或通过 MCP 接入项目，沿着 Git 提交查看一项功能是如何演进的。'
                : '项目成员保存分析后，你可以在这里查看各阶段的提交和验证记录。'
            }
          />
        )
      )}
      {creating && canWrite && (
        <CreateAnalysis close={() => setCreating(false)} saved={onCreated} />
      )}
      {guide && <Guide run={guide.run} close={() => setGuide(undefined)} />}
    </main>
  );
}
