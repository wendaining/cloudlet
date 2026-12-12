import { useMemo, useState } from 'react';
import {
  Button,
  Card,
  Descriptions,
  Empty,
  Space,
  Tag,
  Typography,
} from 'antd';
import type { EvolutionCommit, EvolutionRunDetail } from './evolution.client';
import {
  buildDualTrackModel,
  computeDualTrackLayout,
  roleLabel,
  type StageMetrics,
} from './evolution.rules';
import styles from './evolution.module.css';

type Props = {
  detail: EvolutionRunDetail;
};

function verificationTag(commit: EvolutionCommit) {
  const v = commit.latest_verification;
  if (!v) return null;
  if (v.status === 'passed')
    return <Tag color="success">验证通过 (exit 0)</Tag>;
  if (v.status === 'timed_out') return <Tag color="warning">验证超时</Tag>;
  return <Tag color="error">验证失败 (exit {v.exit_code})</Tag>;
}

function verificationDotClass(commit: EvolutionCommit): string | null {
  const v = commit.latest_verification;
  if (!v) return null;
  if (v.status === 'passed') return styles.verifyPassed;
  if (v.status === 'timed_out') return styles.verifyTimedOut;
  return styles.verifyFailed;
}

export function DualTrackGraph({ detail }: Props) {
  const model = useMemo(() => buildDualTrackModel(detail), [detail]);
  const layout = useMemo(() => computeDualTrackLayout(model), [model]);
  const [selectedStageKey, setSelectedStageKey] = useState<string | null>(null);
  const [selectedCommitSHA, setSelectedCommitSHA] = useState<string | null>(
    null,
  );
  const [detailExpanded, setDetailExpanded] = useState(false);

  const activeStageKey =
    selectedStageKey && model.stageByKey[selectedStageKey]
      ? selectedStageKey
      : (model.stages[0]?.stage.stage_key ?? null);

  const activeCommit = selectedCommitSHA
    ? (model.commits.find((c) => c.commit_sha === selectedCommitSHA) ??
      model.commits[0] ??
      null)
    : (model.commits[0] ?? null);

  const highlightedStageKey = selectedCommitSHA
    ? (activeCommit?.stage_key ?? activeStageKey)
    : activeStageKey;

  const highlightedCommitSet = useMemo(() => {
    if (selectedCommitSHA) return new Set([selectedCommitSHA]);
    if (activeStageKey && model.stageByKey[activeStageKey]) {
      return new Set(model.stageByKey[activeStageKey].commitSHAs);
    }
    return new Set<string>();
  }, [activeStageKey, model.stageByKey, selectedCommitSHA]);

  if (model.stages.length === 0 || model.commits.length === 0) {
    return (
      <Card className={styles.graphCard} size="small">
        <Empty description="尚未写入双轨演化图，可通过右上角「MCP 指引」让 Agent 写入数据。" />
      </Card>
    );
  }

  const activeStageMetrics: StageMetrics | null = highlightedStageKey
    ? (model.stageByKey[highlightedStageKey] ?? null)
    : null;

  return (
    <div data-testid="dual-track-graph">
      <Card
        size="small"
        className={styles.graphCard}
        title={`双轨演化 DAG（${model.stages.length} 阶段 · ${model.commits.length} 提交）`}
        extra={
          <Space size={8}>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              点击节点可展开详情
            </Typography.Text>
            {detailExpanded ? (
              <Button size="small" onClick={() => setDetailExpanded(false)}>
                收起详情
              </Button>
            ) : (
              <Button size="small" onClick={() => setDetailExpanded(true)}>
                展开详情
              </Button>
            )}
          </Space>
        }
      >
        <div className={styles.graphWrapper}>
          <div
            className={styles.graphCanvas}
            style={{ width: layout.canvasWidth, height: layout.canvasHeight }}
          >
            <div className={styles.trackLabelStage}>抽象阶段工作线</div>
            <div className={styles.trackLabelCommit}>提交实际变更线</div>

            <svg
              width={layout.canvasWidth}
              height={layout.canvasHeight}
              viewBox={`0 0 ${layout.canvasWidth} ${layout.canvasHeight}`}
              className={styles.svgLayer}
              aria-label="双轨演化有向图连线"
              data-testid="evolution-links-svg"
            >
              <defs>
                <marker
                  id="evo-arrow-muted"
                  viewBox="0 0 8 8"
                  refX="7"
                  refY="4"
                  markerWidth="6"
                  markerHeight="6"
                  orient="auto"
                >
                  <path d="M0,1 L7,4 L0,7 Z" fill="#bfbfbf" />
                </marker>
                <marker
                  id="evo-arrow-active"
                  viewBox="0 0 8 8"
                  refX="7"
                  refY="4"
                  markerWidth="6"
                  markerHeight="6"
                  orient="auto"
                >
                  <path d="M0,1 L7,4 L0,7 Z" fill="#722ed1" />
                </marker>
                <marker
                  id="evo-arrow-stage"
                  viewBox="0 0 8 8"
                  refX="7"
                  refY="4"
                  markerWidth="6"
                  markerHeight="6"
                  orient="auto"
                >
                  <path d="M0,1 L7,4 L0,7 Z" fill="#9254de" />
                </marker>
                <marker
                  id="evo-arrow-commit"
                  viewBox="0 0 8 8"
                  refX="7"
                  refY="4"
                  markerWidth="6"
                  markerHeight="6"
                  orient="auto"
                >
                  <path d="M0,1 L7,4 L0,7 Z" fill="#13c2c2" />
                </marker>
              </defs>

              {layout.stageEdges.map((e) => (
                <line
                  key={e.id}
                  x1={e.x1}
                  y1={e.y1}
                  x2={e.x2}
                  y2={e.y2}
                  stroke="#b37feb"
                  strokeWidth={1.6}
                  markerEnd="url(#evo-arrow-stage)"
                />
              ))}

              {layout.commitEdges.map((e) => (
                <line
                  key={e.id}
                  x1={e.x1}
                  y1={e.y1}
                  x2={e.x2}
                  y2={e.y2}
                  stroke="#36cfc9"
                  strokeWidth={1.6}
                  markerEnd="url(#evo-arrow-commit)"
                />
              ))}

              {layout.linkEdges.map((e) => {
                const isHighlighted =
                  e.commitSHA !== undefined &&
                  highlightedCommitSet.has(e.commitSHA) &&
                  e.stageKey === highlightedStageKey;
                const midY = (e.y1 + e.y2) / 2;
                const d = `M ${e.x1} ${e.y1} C ${e.x1} ${midY}, ${e.x2} ${midY}, ${e.x2} ${e.y2}`;
                return (
                  <path
                    key={e.id}
                    data-testid={`evolution-link-${e.stageKey}-${e.shortSHA}`}
                    data-highlighted={isHighlighted ? 'true' : 'false'}
                    d={d}
                    fill="none"
                    stroke={isHighlighted ? '#722ed1' : '#bfbfbf'}
                    strokeWidth={isHighlighted ? 2.4 : 1.3}
                    strokeOpacity={isHighlighted ? 0.95 : 0.55}
                    markerEnd={
                      isHighlighted
                        ? 'url(#evo-arrow-active)'
                        : 'url(#evo-arrow-muted)'
                    }
                  />
                );
              })}
            </svg>

            {layout.stages.map((node) => {
              const item = node.data;
              const isActive = item.stage.stage_key === highlightedStageKey;
              return (
                <button
                  key={item.stage.id}
                  type="button"
                  title={`${item.stage.title}\n${item.stage.summary || item.stage.goal}`}
                  data-testid={`evolution-stage-${item.stage.stage_key}`}
                  style={{
                    left: node.x,
                    top: node.y,
                    width: node.width,
                    height: node.height,
                  }}
                  className={`${styles.nodeButton} ${styles.stageNode} ${isActive ? styles.stageNodeActive : ''}`}
                  onClick={() => {
                    setSelectedCommitSHA(null);
                    setSelectedStageKey(item.stage.stage_key);
                    setDetailExpanded(true);
                  }}
                >
                  <div className={styles.nodeTitle}>
                    {item.stage.ordinal + 1}. {item.stage.title}
                  </div>
                  <div className={styles.nodeSub}>
                    <span>{item.commits.length} 提交</span>
                    <span>
                      <span className={styles.statsPlus}>
                        +{item.totalInsertions}
                      </span>{' '}
                      <span className={styles.statsMinus}>
                        -{item.totalDeletions}
                      </span>
                    </span>
                  </div>
                </button>
              );
            })}

            {layout.commits.map((node) => {
              const commit = node.data;
              const isSelected = activeCommit?.commit_sha === commit.commit_sha;
              const isHighlighted = highlightedCommitSet.has(commit.commit_sha);
              const dotClass = verificationDotClass(commit);
              return (
                <button
                  key={commit.id}
                  type="button"
                  title={`${commit.short_sha} · ${commit.subject}`}
                  data-testid={`evolution-commit-${commit.short_sha}`}
                  data-highlighted={isHighlighted ? 'true' : 'false'}
                  style={{
                    left: node.x,
                    top: node.y,
                    width: node.width,
                    height: node.height,
                  }}
                  className={`${styles.nodeButton} ${styles.commitNode} ${isSelected ? styles.commitNodeActive : ''} ${!isHighlighted ? styles.dimmed : ''}`}
                  onClick={() => {
                    setSelectedCommitSHA(commit.commit_sha);
                    setSelectedStageKey(commit.stage_key);
                    setDetailExpanded(true);
                  }}
                >
                  <div className={styles.nodeTop}>
                    <span className={styles.roleBadge}>
                      {roleLabel(commit.role)}
                    </span>
                    <span className={styles.mono}>{commit.short_sha}</span>
                    {dotClass ? (
                      <span
                        className={`${styles.verifyDot} ${dotClass}`}
                        title={commit.latest_verification?.status}
                      />
                    ) : null}
                  </div>
                  <div className={styles.nodeTitle}>{commit.subject}</div>
                  <div className={styles.nodeSub}>
                    <span>{commit.files_changed} 文件</span>
                    <span>
                      <span className={styles.statsPlus}>
                        +{commit.insertions}
                      </span>{' '}
                      <span className={styles.statsMinus}>
                        -{commit.deletions}
                      </span>
                    </span>
                  </div>
                </button>
              );
            })}
          </div>
        </div>
      </Card>

      {detailExpanded ? (
        <Card
          size="small"
          data-testid="evolution-detail-panel"
          title={
            selectedCommitSHA && activeCommit
              ? `提交详情 · ${activeCommit.short_sha}`
              : `阶段详情 · ${activeStageMetrics?.stage.title ?? ''}`
          }
          extra={
            <Button size="small" onClick={() => setDetailExpanded(false)}>
              收起
            </Button>
          }
        >
          {activeStageMetrics && !selectedCommitSHA ? (
            <Descriptions column={1} size="small">
              <Descriptions.Item label="阶段目标">
                {activeStageMetrics.stage.goal || '未填写'}
              </Descriptions.Item>
              <Descriptions.Item label="工作摘要">
                {activeStageMetrics.stage.summary || '未填写'}
              </Descriptions.Item>
              <Descriptions.Item label="关联提交">
                <Space wrap size={4}>
                  {activeStageMetrics.commits.map((c) => (
                    <Tag
                      key={c.id}
                      color="cyan"
                      style={{ cursor: 'pointer' }}
                      onClick={() => setSelectedCommitSHA(c.commit_sha)}
                    >
                      {c.short_sha} · {c.subject}
                    </Tag>
                  ))}
                </Space>
              </Descriptions.Item>
            </Descriptions>
          ) : null}

          {activeCommit && selectedCommitSHA ? (
            <Descriptions column={1} size="small">
              <Descriptions.Item label="提交信息">
                <Typography.Text code>
                  {activeCommit.commit_sha}
                </Typography.Text>{' '}
                · {activeCommit.subject}
              </Descriptions.Item>
              <Descriptions.Item label="所属阶段">
                {model.stageByKey[activeCommit.stage_key]?.stage.title ??
                  activeCommit.stage_key}
              </Descriptions.Item>
              <Descriptions.Item label="演进解读">
                {activeCommit.change_summary || '未填写'}
              </Descriptions.Item>
              <Descriptions.Item label="变更文件">
                {activeCommit.diff_files.length > 0 ? (
                  <Space orientation="vertical" size={2}>
                    {activeCommit.diff_files.map((f) => (
                      <div key={f.path} className={styles.mono}>
                        {f.path}{' '}
                        <span className={styles.statsPlus}>
                          +{f.insertions}
                        </span>{' '}
                        <span className={styles.statsMinus}>
                          -{f.deletions}
                        </span>
                      </div>
                    ))}
                  </Space>
                ) : (
                  '无文件变更记录'
                )}
              </Descriptions.Item>
              {activeCommit.latest_verification ? (
                <Descriptions.Item label="隔离验证">
                  <Space orientation="vertical" style={{ width: '100%' }}>
                    <div>
                      {verificationTag(activeCommit)}{' '}
                      <Typography.Text code>
                        {activeCommit.latest_verification.command.join(' ')}
                      </Typography.Text>{' '}
                      ({activeCommit.latest_verification.duration_ms} ms)
                    </div>
                    <pre className={styles.logPre}>
                      {activeCommit.latest_verification.output || '(无输出)'}
                    </pre>
                  </Space>
                </Descriptions.Item>
              ) : null}
            </Descriptions>
          ) : null}
        </Card>
      ) : null}
    </div>
  );
}
