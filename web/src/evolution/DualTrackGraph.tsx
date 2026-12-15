import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from 'react';
import { Button } from 'antd';
import {
  Check,
  ChevronLeft,
  ChevronRight,
  Clock,
  GitCommitHorizontal,
  GitFork,
  Layers,
  PanelBottomClose,
  PanelBottomOpen,
  X,
} from 'lucide-react';
import { useSearchParams } from 'react-router';
import { EmptyState } from '../work/Shared';
import type { EvolutionCommit, EvolutionRunDetail } from './evolution.client';
import {
  buildDualTrackModel,
  computeDualTrackLayout,
  roleLabel,
} from './evolution.rules';
import { CommitDetail, StageDetail, LineChanges } from './Details';
import s from './evolution.module.css';

type Model = ReturnType<typeof buildDualTrackModel>;
type Props = { detail: EvolutionRunDetail; model: Model };
type Selection = { stage: string } | { commit: string };

function Verification({ commit }: { commit: EvolutionCommit }) {
  const result = commit.latest_verification;
  if (!result) return null;
  const [Icon, label] =
    result.status === 'passed'
      ? [Check, '验证通过']
      : result.status === 'timed_out'
        ? [Clock, '验证超时']
        : [X, '验证未通过'];
  return (
    <span
      className={s.verification}
      data-result={result.status}
      aria-label={label}
      title={label}
    >
      <Icon size={12} strokeWidth={2.6} />
    </span>
  );
}

export function DualTrackGraph(props: Props) {
  if (!props.model.stages.length)
    return (
      <EmptyState
        icon={<GitFork size={23} />}
        title="等待分析结果"
        body="Agent 保存阶段和提交后，演化图会自动显示在这里。"
      />
    );
  return <Chart {...props} />;
}

function Chart({ detail, model }: Props) {
  const [params, setParams] = useSearchParams();
  const stageKey = params.get('stage');
  const sha = params.get('commit');
  const commitIndex = model.commits.findIndex((c) => c.commit_sha === sha);
  const commit = model.commits[commitIndex];
  const selectedIndex = model.stages.findIndex(
    (group) => group.stage.stage_key === (commit?.stage_key ?? stageKey),
  );
  const selected = model.stages[selectedIndex];
  const invalid =
    (!!stageKey && !!sha) || (!!sha && !commit) || (!!stageKey && !selected);
  const active = invalid ? undefined : (selected ?? model.stages[0]);
  const [width, setWidth] = useState(0);
  const scroll = useRef<HTMLDivElement>(null);
  const layout = useMemo(
    () => computeDualTrackLayout(model, width),
    [model, width],
  );
  const pick = (selection?: Selection) =>
    setParams({ run: detail.run.id, ...selection }, { replace: true });
  const isLinked = (c: EvolutionCommit) =>
    commit
      ? commit.commit_sha === c.commit_sha
      : c.stage_key === active?.stage.stage_key;

  useEffect(() => {
    const pane = scroll.current!;
    const observer = new ResizeObserver(([entry]) =>
      setWidth(Math.floor(entry.contentRect.width)),
    );
    observer.observe(pane);
    return () => observer.disconnect();
  }, []);
  useEffect(() => {
    const pane = scroll.current!;
    const button = pane.querySelector<HTMLButtonElement>(
      'button[aria-pressed=true]',
    );
    if (!button) return;
    const x = button.offsetLeft;
    if (
      x < pane.scrollLeft + 8 ||
      x + button.offsetWidth > pane.scrollLeft + pane.clientWidth - 8
    ) {
      pane.scrollLeft = x - (pane.clientWidth - button.offsetWidth) / 2;
    }
  }, [sha, stageKey, width]);

  function move(
    event: KeyboardEvent<HTMLButtonElement>,
    row: 'stage' | 'commit',
    i: number,
  ) {
    let index = i;
    let track = row;
    switch (event.key) {
      case 'ArrowLeft':
        index--;
        break;
      case 'ArrowRight':
        index++;
        break;
      case 'Home':
        index = 0;
        break;
      case 'End':
        index = layout[row === 'stage' ? 'stages' : 'commits'].length - 1;
        break;
      case 'ArrowDown': {
        if (row !== 'stage') return;
        track = 'commit';
        index = model.commits.findIndex(
          (c) => c.stage_key === model.stages[i].stage.stage_key,
        );
        break;
      }
      case 'ArrowUp': {
        if (row !== 'commit') return;
        track = 'stage';
        index = model.stages.findIndex(
          (group) => group.stage.stage_key === model.commits[i].stage_key,
        );
        break;
      }
      default:
        return;
    }
    event.preventDefault();
    const buttons = scroll.current?.querySelectorAll<HTMLButtonElement>(
      `button[data-track="${track}"]`,
    );
    buttons?.[index]?.focus();
  }

  const overflow = layout.canvasWidth > width && width > 0;
  return (
    <section
      data-testid="dual-track-graph"
      aria-label="双轨演化图"
      className={s.diagram}
    >
      <header className={s.chartHeader}>
        <div className={s.tracks}>
          <span>
            <Layers size={16} />
            {model.stages.length} 个阶段
          </span>
          <span>
            <GitCommitHorizontal size={18} />
            {model.commits.length} 次提交
          </span>
        </div>
        <div className={s.controls}>
          {overflow && (
            <>
              <Button
                type="text"
                size="small"
                aria-label="查看前面的节点"
                title="向前浏览"
                icon={<ChevronLeft size={17} />}
                onClick={() =>
                  scroll.current?.scrollBy({
                    left: -Math.max(180, width * 0.75),
                  })
                }
              />
              <Button
                type="text"
                size="small"
                aria-label="查看后面的节点"
                title="向后浏览"
                icon={<ChevronRight size={17} />}
                onClick={() =>
                  scroll.current?.scrollBy({
                    left: Math.max(180, width * 0.75),
                  })
                }
              />
            </>
          )}
          <Button
            type="text"
            size="small"
            aria-label={selected ? '收起详情' : '展开详情'}
            aria-expanded={!!selected}
            icon={
              selected ? (
                <PanelBottomClose size={15} />
              ) : (
                <PanelBottomOpen size={15} />
              )
            }
            onClick={() =>
              pick(
                selected
                  ? undefined
                  : { stage: model.stages[0].stage.stage_key },
              )
            }
          >
            {selected ? '收起详情' : '展开详情'}
          </Button>
        </div>
      </header>
      <div className={s.scroll} ref={scroll}>
        <div
          className={s.canvas}
          style={{ width: layout.canvasWidth, height: layout.canvasHeight }}
        >
          <svg
            data-testid="evolution-links-svg"
            aria-hidden="true"
            width={layout.canvasWidth}
            height={layout.canvasHeight}
            className={s.connections}
          >
            {[...layout.stageEdges, ...layout.commitEdges].map((edge) => (
              <line
                key={edge.id}
                x1={edge.x1}
                x2={edge.x2}
                y1={edge.y}
                y2={edge.y}
              />
            ))}
            {layout.linkEdges.map(({ commit: c, x1, x2, y1, y2 }) => {
              const y = (y1 + y2) / 2;
              return (
                <path
                  key={c.id}
                  data-testid={`evolution-link-${c.stage_key}-${c.short_sha}`}
                  data-highlighted={isLinked(c)}
                  d={`M${x1} ${y1} C${x1} ${y},${x2} ${y},${x2} ${y2}`}
                />
              );
            })}
          </svg>
          <div role="group" aria-label="工作阶段">
            {layout.stages.map(({ data: group, x, y, width, height }, i) => {
              const { stage } = group;
              return (
                <button
                  key={stage.id}
                  type="button"
                  data-track="stage"
                  aria-pressed={selectedIndex === i && !commit}
                  title={stage.title}
                  data-highlighted={active?.stage.stage_key === stage.stage_key}
                  data-testid={`evolution-stage-${stage.stage_key}`}
                  style={{ left: x, top: y, width, height }}
                  onKeyDown={(e) => move(e, 'stage', i)}
                  onClick={() => pick({ stage: stage.stage_key })}
                  className={s.stage}
                >
                  <span className={s.stageIndex}>{i + 1}</span>
                  <span className={s.stageInfo}>
                    <strong>{stage.title}</strong>
                    <small>{group.commits.length} 次提交</small>
                  </span>
                </button>
              );
            })}
          </div>
          <div role="group" aria-label="Git 提交">
            {layout.commits.map(({ data: c, x, y, width, height }, i) => (
              <button
                key={c.id}
                type="button"
                data-track="commit"
                aria-pressed={commitIndex === i}
                data-highlighted={isLinked(c)}
                data-testid={`evolution-commit-${c.short_sha}`}
                style={{ left: x, top: y, width, height }}
                title={c.subject}
                onKeyDown={(e) => move(e, 'commit', i)}
                onClick={() => pick({ commit: c.commit_sha })}
                className={s.commit}
              >
                <span className={s.pin} />
                <span className={s.entry}>
                  <span className={s.topLine}>
                    <code>{c.short_sha}</code>
                    {c.role !== 'evolution' && (
                      <small>{roleLabel(c.role)}</small>
                    )}
                    <Verification commit={c} />
                  </span>
                  <strong>{c.subject}</strong>
                  <span className={s.stat}>
                    {c.files_changed} 个文件
                    <LineChanges
                      insertions={c.insertions}
                      deletions={c.deletions}
                    />
                  </span>
                </span>
              </button>
            ))}
          </div>
        </div>
      </div>
      <p className={s.legend}>
        文件和行数按相邻选定版本比较。选择提交可查看比较基准。
      </p>
      {invalid ? (
        <p role="alert" className={s.invalid}>
          指定的阶段或提交不在这份分析中。
          <Button type="link" onClick={() => pick()}>
            查看完整记录
          </Button>
        </p>
      ) : (
        selected && (
          <div data-testid="evolution-detail-panel" className={s.details}>
            {commit ? (
              <CommitDetail
                key={commit.id}
                commit={commit}
                previous={model.commits[commitIndex - 1]}
                group={selected}
                showStage={() => pick({ stage: selected.stage.stage_key })}
                history={detail.verifications.filter(
                  (v) => v.commit_sha === commit.commit_sha,
                )}
              />
            ) : (
              <StageDetail
                group={selected}
                index={selectedIndex}
                showCommit={(value) => pick({ commit: value })}
              />
            )}
          </div>
        )
      )}
    </section>
  );
}
