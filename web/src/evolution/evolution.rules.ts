import type {
  EvolutionCommit,
  EvolutionRunDetail,
  EvolutionStage,
} from './evolution.client';

export type StageMetrics = {
  stage: EvolutionStage;
  commits: EvolutionCommit[];
  commitSHAs: string[];
  totalInsertions: number;
  totalDeletions: number;
  passedVerifications: number;
};

export type DualTrackLink = {
  id: string;
  stageKey: string;
  commitSHA: string;
  shortSHA: string;
  stageIndex: number;
  commitIndex: number;
};

export type DualTrackModel = {
  stages: StageMetrics[];
  commits: EvolutionCommit[];
  links: DualTrackLink[];
  stageByKey: Record<string, StageMetrics>;
};

export function validateEvolutionTitle(value: string): string | null {
  const trimmed = value.trim();
  if (!trimmed) return '请输入演化任务标题';
  if (Array.from(trimmed).length > 120) return '任务标题不能超过 120 个字符';
  return null;
}

export function validateEvolutionRepoURL(value: string): string | null {
  const trimmed = value.trim();
  if (!trimmed) return '请输入 Git 仓库地址';
  if (trimmed.length > 512) return '仓库地址不能超过 512 个字符';
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return '仓库地址必须是有效的绝对 URL';
  }
  if (parsed.username || parsed.password) {
    return '仓库地址不能包含内嵌账号密码';
  }
  if (parsed.protocol === 'https:') return null;
  if (parsed.protocol === 'http:') {
    const host = parsed.hostname.toLowerCase();
    if (host === 'localhost' || host === '127.0.0.1' || host === '[::1]') {
      return null;
    }
    return '非本地回环地址必须使用 HTTPS';
  }
  return '仅支持 HTTPS 或本地回环 HTTP Git 仓库地址';
}

export function parseVerifyCommand(raw: string): string[] {
  const trimmed = raw.trim();
  if (!trimmed) return [];
  return trimmed.split(/\s+/u).filter(Boolean);
}

export function buildDualTrackModel(
  detail: Pick<EvolutionRunDetail, 'stages' | 'commits'>,
): DualTrackModel {
  const sortedStages = [...detail.stages].sort((a, b) => a.ordinal - b.ordinal);
  const sortedCommits = [...detail.commits].sort(
    (a, b) => a.ordinal - b.ordinal,
  );

  const stageIndexByKey = new Map<string, number>();
  const stageByKey: Record<string, StageMetrics> = {};
  const stages: StageMetrics[] = sortedStages.map((stage, index) => {
    stageIndexByKey.set(stage.stage_key, index);
    const metrics: StageMetrics = {
      stage,
      commits: [],
      commitSHAs: [],
      totalInsertions: 0,
      totalDeletions: 0,
      passedVerifications: 0,
    };
    stageByKey[stage.stage_key] = metrics;
    return metrics;
  });

  const links: DualTrackLink[] = [];
  sortedCommits.forEach((commit, commitIndex) => {
    const metrics = stageByKey[commit.stage_key];
    const stageIndex = stageIndexByKey.get(commit.stage_key);
    if (metrics && stageIndex !== undefined) {
      metrics.commits.push(commit);
      metrics.commitSHAs.push(commit.commit_sha);
      metrics.totalInsertions += commit.insertions;
      metrics.totalDeletions += commit.deletions;
      if (commit.latest_verification?.status === 'passed') {
        metrics.passedVerifications += 1;
      }
      links.push({
        id: `${commit.stage_key}:${commit.commit_sha}`,
        stageKey: commit.stage_key,
        commitSHA: commit.commit_sha,
        shortSHA: commit.short_sha,
        stageIndex,
        commitIndex,
      });
    }
  });

  return {
    stages,
    commits: sortedCommits,
    links,
    stageByKey,
  };
}

export function buildAgentPrompt(options: {
  projectID: string;
  runID?: string;
  repoURL?: string;
  featureQuery?: string;
}): string {
  const { projectID, runID, repoURL, featureQuery } = options;
  if (runID) {
    return [
      `请使用 Cloudlet MCP 工具（/mcp）分析项目 ${projectID} 的演化任务 ${runID}：`,
      featureQuery ? `目标功能：${featureQuery}` : null,
      repoURL ? `仓库地址：${repoURL}` : null,
      `1. 调用 search_evolution_history 定位该功能首次引入的最小 commit 与后续关键演进 commit；`,
      `2. 调用 checkout_evolution_commit / inspect_evolution_commit 在隔离 worktree 查看代码与 diff；`,
      `3. 调用 verify_evolution_commit 对关键节点执行隔离验证；`,
      `4. 调用 save_evolution_graph 提交抽象阶段线（stages）与实际提交线（commits）的双轨映射。`,
    ]
      .filter(Boolean)
      .join('\n');
  }
  return [
    `请直接通过 Cloudlet MCP 工具（/mcp）为项目 ${projectID} 发起一次功能演化拆解：`,
    `1. 调用 create_evolution_run（传入 project_id、title、repo_url、feature_query）；`,
    `2. 调用 search_evolution_history 找出功能首次引入的最小版本与演进节点；`,
    `3. 调用 checkout_evolution_commit、inspect_evolution_commit 与 verify_evolution_commit 隔离检出并验证；`,
    `4. 调用 save_evolution_graph 写入双轨演化图（结果将自动显示在本页面）。`,
  ].join('\n');
}

export function roleLabel(role: EvolutionCommit['role']): string {
  switch (role) {
    case 'minimal_intro':
      return '最小引入';
    case 'evolution':
      return '关键演进';
    case 'current':
      return '当前版本';
  }
}

export function sourceLabel(source: string): string {
  switch (source) {
    case 'mcp':
      return 'MCP 直连';
    case 'web':
      return 'Web 创建';
    default:
      return 'API 创建';
  }
}

export function runStatusLabel(status: string): string {
  switch (status) {
    case 'ready':
      return '已完成';
    case 'in_progress':
      return '分析中';
    case 'failed':
      return '失败';
    default:
      return '待开始';
  }
}
