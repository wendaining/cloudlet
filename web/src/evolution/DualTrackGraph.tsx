import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Card, Descriptions, Empty, Space, Tag, Typography } from 'antd';
import type { EvolutionCommit, EvolutionRunDetail } from './evolution.client';
import {
  buildDualTrackModel,
  roleLabel,
  type StageMetrics,
} from './evolution.rules';
import styles from './evolution.module.css';

type LinkCoord = {
  id: string;
  stageKey: string;
  commitSHA: string;
  x1: number;
  x2: number;
};

type Props = {
  detail: EvolutionRunDetail;
};

function verificationStatusTag(commit: EvolutionCommit) {
  const v = commit.latest_verification;
  if (!v) return <Tag>未运行验证</Tag>;
  if (v.status === 'passed')
    return <Tag color="success">验证通过 (exit 0)</Tag>;
  if (v.status === 'timed_out') return <Tag color="warning">验证超时</Tag>;
  return <Tag color="error">验证失败 (exit {v.exit_code})</Tag>;
}

export function DualTrackGraph({ detail }: Props) {
  const model = useMemo(() => buildDualTrackModel(detail), [detail]);
  const [selectedStageKey, setSelectedStageKey] = useState<string | null>(null);
  const [selectedCommitSHA, setSelectedCommitSHA] = useState<string | null>(
    null,
  );
  const [coords, setCoords] = useState<LinkCoord[]>([]);

  const canvasRef = useRef<HTMLDivElement | null>(null);
  const stageRefs = useRef<Record<string, HTMLButtonElement | null>>({});
  const commitRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  const activeStageKey = useMemo(() => {
    if (selectedStageKey && model.stageByKey[selectedStageKey]) {
      return selectedStageKey;
    }
    return model.stages[0]?.stage.stage_key ?? null;
  }, [model, selectedStageKey]);

  const activeCommit = useMemo(() => {
    if (selectedCommitSHA) {
      const found = model.commits.find(
        (c) => c.commit_sha === selectedCommitSHA,
      );
      if (found) return found;
    }
    return model.commits[0] ?? null;
  }, [model, selectedCommitSHA]);

  const highlightedStageKey = selectedCommitSHA
    ? (activeCommit?.stage_key ?? activeStageKey)
    : activeStageKey;

  const highlightedCommitSet = useMemo(() => {
    if (selectedCommitSHA) {
      return new Set([selectedCommitSHA]);
    }
    if (activeStageKey && model.stageByKey[activeStageKey]) {
      return new Set(model.stageByKey[activeStageKey].commitSHAs);
    }
    return new Set<string>();
  }, [activeStageKey, model.stageByKey, selectedCommitSHA]);

  const measureLinks = useCallback(() => {
    const canvas = canvasRef.current;
    if (!canvas || model.links.length === 0) {
      setCoords([]);
      return;
    }
    const canvasRect = canvas.getBoundingClientRect();
    const width = Math.max(canvasRect.width, 680);
    const next: LinkCoord[] = model.links.map((link) => {
      const sEl = stageRefs.current[link.stageKey];
      const cEl = commitRefs.current[link.commitSHA];
      if (sEl && cEl && canvasRect.width > 0) {
        const sRect = sEl.getBoundingClientRect();
        const cRect = cEl.getBoundingClientRect();
        return {
          id: link.id,
          stageKey: link.stageKey,
          commitSHA: link.commitSHA,
          x1: sRect.left - canvasRect.left + sRect.width / 2,
          x2: cRect.left - canvasRect.left + cRect.width / 2,
        };
      }
      const sStep = width / Math.max(model.stages.length, 1);
      const cStep = width / Math.max(model.commits.length, 1);
      return {
        id: link.id,
        stageKey: link.stageKey,
        commitSHA: link.commitSHA,
        x1: sStep * (link.stageIndex + 0.5),
        x2: cStep * (link.commitIndex + 0.5),
      };
    });
    setCoords(next);
  }, [model]);

  useEffect(() => {
    const frame = requestAnimationFrame(measureLinks);
    if (typeof ResizeObserver === 'undefined' || !canvasRef.current) {
      return () => cancelAnimationFrame(frame);
    }
    const observer = new ResizeObserver(measureLinks);
    observer.observe(canvasRef.current);
    return () => {
      cancelAnimationFrame(frame);
      observer.disconnect();
    };
  }, [measureLinks]);

  if (model.stages.length === 0 || model.commits.length === 0) {
    return (
      <Card className={styles.section}>
        <Empty description="尚未写入双轨演化图，可通过下方指引让 Agent 经 MCP 提交阶段与提交映射。" />
      </Card>
    );
  }

  const activeStageMetrics: StageMetrics | null = highlightedStageKey
    ? (model.stageByKey[highlightedStageKey] ?? null)
    : null;

  return (
    <div className={styles.section} data-testid="dual-track-graph">
      <Card
        title="双轨功能演化图（抽象阶段工作线 ↔ 提交实际变更线）"
        className={styles.section}
      >
        <div className={styles.graphWrapper}>
          <div className={styles.graphCanvas} ref={canvasRef}>
            <div className={styles.trackHeader}>
              <Tag color="purple">主线 A</Tag>
              <span>抽象阶段工作线（各阶段在做什么）</span>
            </div>
            <div className={styles.trackRow}>
              {model.stages.map((item) => {
                const isActive = item.stage.stage_key === highlightedStageKey;
                return (
                  <button
                    key={item.stage.id}
                    type="button"
                    ref={(el) => {
                      stageRefs.current[item.stage.stage_key] = el;
                    }}
                    data-testid={`evolution-stage-${item.stage.stage_key}`}
                    className={`${styles.stageCard} ${isActive ? styles.stageCardActive : ''}`}
                    onClick={() => {
                      setSelectedCommitSHA(null);
                      setSelectedStageKey(item.stage.stage_key);
                    }}
                  >
                    <div className={styles.cardTitle}>
                      阶段 {item.stage.ordinal + 1} · {item.stage.title}
                    </div>
                    <div className={styles.cardMeta}>
                      <div>{item.stage.summary || item.stage.goal}</div>
                      <div>
                        关联 {item.commits.length} 个提交 ·{' '}
                        <span className={styles.statsPlus}>
                          +{item.totalInsertions}
                        </span>{' '}
                        <span className={styles.statsMinus}>
                          -{item.totalDeletions}
                        </span>
                      </div>
                    </div>
                  </button>
                );
              })}
            </div>

            <svg
              className={styles.linkLayer}
              aria-label="阶段与提交映射连线"
              data-testid="evolution-links-svg"
            >
              {coords.map((link) => {
                const isHighlighted =
                  highlightedCommitSet.has(link.commitSHA) &&
                  link.stageKey === highlightedStageKey;
                const d = `M ${link.x1} 4 C ${link.x1} 38, ${link.x2} 38, ${link.x2} 72`;
                const short = link.commitSHA.slice(0, 7);
                return (
                  <path
                    key={link.id}
                    data-testid={`evolution-link-${link.stageKey}-${short}`}
                    data-highlighted={isHighlighted ? 'true' : 'false'}
                    d={d}
                    fill="none"
                    stroke={isHighlighted ? '#722ed1' : '#bfbfbf'}
                    strokeWidth={isHighlighted ? 2.8 : 1.5}
                    strokeOpacity={isHighlighted ? 0.95 : 0.45}
                  />
                );
              })}
            </svg>

            <div className={styles.trackHeader}>
              <Tag color="cyan">主线 B</Tag>
              <span>提交 / 实际变更线（最小引入 → 演进 → 当前）</span>
            </div>
            <div className={styles.trackRow}>
              {model.commits.map((commit) => {
                const isSelected =
                  activeCommit?.commit_sha === commit.commit_sha;
                const isHighlighted = highlightedCommitSet.has(
                  commit.commit_sha,
                );
                return (
                  <button
                    key={commit.id}
                    type="button"
                    ref={(el) => {
                      commitRefs.current[commit.commit_sha] = el;
                    }}
                    data-testid={`evolution-commit-${commit.short_sha}`}
                    data-highlighted={isHighlighted ? 'true' : 'false'}
                    className={`${styles.commitCard} ${isSelected ? styles.commitCardActive : ''} ${!isHighlighted ? styles.dimmed : ''}`}
                    onClick={() => {
                      setSelectedCommitSHA(commit.commit_sha);
                      setSelectedStageKey(commit.stage_key);
                    }}
                  >
                    <Space size={4} wrap style={{ marginBottom: 4 }}>
                      <Tag color="blue">{roleLabel(commit.role)}</Tag>
                      <Tag className={styles.mono}>{commit.short_sha}</Tag>
                    </Space>
                    <div className={styles.cardTitle}>{commit.subject}</div>
                    <div className={styles.cardMeta}>
                      <div>
                        {commit.files_changed} 文件 ·{' '}
                        <span className={styles.statsPlus}>
                          +{commit.insertions}
                        </span>{' '}
                        <span className={styles.statsMinus}>
                          -{commit.deletions}
                        </span>
                      </div>
                      <div style={{ marginTop: 4 }}>
                        {verificationStatusTag(commit)}
                      </div>
                    </div>
                  </button>
                );
              })}
            </div>
          </div>
        </div>
      </Card>

      {activeStageMetrics ? (
        <Card
          title={`当前阶段：${activeStageMetrics.stage.title}`}
          className={styles.section}
        >
          <Descriptions column={1} size="small">
            <Descriptions.Item label="阶段标识">
              <Typography.Text code>
                {activeStageMetrics.stage.stage_key}
              </Typography.Text>
            </Descriptions.Item>
            <Descriptions.Item label="阶段目标">
              {activeStageMetrics.stage.goal || '未填写'}
            </Descriptions.Item>
            <Descriptions.Item label="工作摘要">
              {activeStageMetrics.stage.summary || '未填写'}
            </Descriptions.Item>
            <Descriptions.Item label="关联提交">
              <Space wrap>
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
        </Card>
      ) : null}

      {activeCommit ? (
        <Card
          title={`提交详情：${activeCommit.short_sha} · ${activeCommit.subject}`}
          data-testid="evolution-commit-detail"
        >
          <Descriptions column={1} size="small">
            <Descriptions.Item label="完整 SHA">
              <Typography.Text code>{activeCommit.commit_sha}</Typography.Text>
            </Descriptions.Item>
            <Descriptions.Item label="归属阶段">
              {model.stageByKey[activeCommit.stage_key]?.stage.title ??
                activeCommit.stage_key}
            </Descriptions.Item>
            <Descriptions.Item label="作者与时间">
              {activeCommit.author || '未知'}{' '}
              {activeCommit.committed_at
                ? `· ${activeCommit.committed_at}`
                : ''}
            </Descriptions.Item>
            <Descriptions.Item label="演进解读">
              {activeCommit.change_summary || '未填写'}
            </Descriptions.Item>
            <Descriptions.Item label="文件变更统计">
              {activeCommit.diff_files.length > 0 ? (
                <Space direction="vertical" size={2}>
                  {activeCommit.diff_files.map((f) => (
                    <div key={f.path} className={styles.mono}>
                      {f.path}{' '}
                      <span className={styles.statsPlus}>+{f.insertions}</span>{' '}
                      <span className={styles.statsMinus}>-{f.deletions}</span>
                    </div>
                  ))}
                </Space>
              ) : (
                '无文件变更记录'
              )}
            </Descriptions.Item>
            <Descriptions.Item label="隔离验证证据">
              {activeCommit.latest_verification ? (
                <Space direction="vertical" style={{ width: '100%' }}>
                  <div>
                    {verificationStatusTag(activeCommit)} · 命令：
                    <Typography.Text code>
                      {activeCommit.latest_verification.command.join(' ')}
                    </Typography.Text>{' '}
                    · 耗时 {activeCommit.latest_verification.duration_ms} ms
                  </div>
                  <pre className={styles.logPre}>
                    {activeCommit.latest_verification.output || '(无输出)'}
                  </pre>
                </Space>
              ) : (
                '尚未针对该提交运行隔离验证命令'
              )}
            </Descriptions.Item>
          </Descriptions>
        </Card>
      ) : null}
    </div>
  );
}
