import type {
  EvolutionCommit,
  EvolutionRunDetail,
  EvolutionStage,
} from './evolution.client';

export function validateEvolutionTitle(value: string): string | null {
  const trimmed = value.trim();
  if (!trimmed) return '请输入演化任务标题';
  if (Array.from(trimmed).length > 120) return '任务标题不能超过 120 个字符';
  return null;
}

export function validateEvolutionRepoURL(value: string): string | null {
  const trimmed = value.trim();
  if (!trimmed) return '请输入 Git 仓库地址';
  if (new TextEncoder().encode(trimmed).length > 512)
    return '仓库地址不能超过 512 字节';
  if (!URL.canParse(trimmed) || /[\p{Cc}\\]/u.test(trimmed))
    return '请输入有效的 Git 仓库地址';
  const parsed = new URL(trimmed);
  if (
    parsed.username ||
    parsed.password ||
    trimmed.includes('?') ||
    trimmed.includes('#')
  ) {
    return '请移除地址中的账号、密码、查询参数和片段';
  }
  if (parsed.protocol === 'https:') {
    if (parsed.port) return 'HTTPS 仓库请使用 443 端口';
    if (parsed.pathname === '/') return '请填写 Git 仓库的完整路径';
    return null;
  }
  if (parsed.protocol === 'http:') {
    const host = parsed.hostname.toLowerCase();
    if (
      host === 'localhost' ||
      /^127\.\d+\.\d+\.\d+$/u.test(host) ||
      host === '[::1]'
    )
      return parsed.port === '0' ? '回环仓库须指定有效端口' : null;
    return '非本地回环地址必须使用 HTTPS';
  }
  return '仅支持 HTTPS 或本地回环 HTTP Git 仓库地址';
}

// Accept an explicit argument array. Arguments containing spaces remain intact.
export function parseVerifyCommand(raw: string): string[] {
  if (!raw.trim()) return [];
  const command: unknown = JSON.parse(raw);
  if (
    !Array.isArray(command) ||
    command.length < 1 ||
    command.length > 32 ||
    !command.every(
      (arg) =>
        typeof arg === 'string' && arg.trim() !== '' && !arg.includes('\0'),
    )
  ) {
    throw new Error('请按顺序填写程序和参数，最多 32 项');
  }
  return command;
}

export type StageMetrics = {
  stage: EvolutionStage;
  commits: EvolutionCommit[];
  totalInsertions: number;
  totalDeletions: number;
};

export function buildDualTrackModel(
  detail: Pick<EvolutionRunDetail, 'stages' | 'commits'>,
) {
  const stageByKey = new Map<string, StageMetrics>();
  const stages = detail.stages
    .toSorted((a, b) => a.ordinal - b.ordinal)
    .map((stage) => {
      if (stageByKey.has(stage.stage_key))
        throw new Error(`阶段标识重复，${stage.stage_key}`);
      const entry: StageMetrics = {
        stage,
        commits: [],
        totalInsertions: 0,
        totalDeletions: 0,
      };
      stageByKey.set(stage.stage_key, entry);
      return entry;
    });
  const commits = detail.commits.toSorted((a, b) => a.ordinal - b.ordinal);
  const commitBySHA = new Map<string, EvolutionCommit>();
  for (const commit of commits) {
    const group = stageByKey.get(commit.stage_key);
    if (!group) throw new Error(`提交 ${commit.short_sha} 找不到所属阶段`);
    if (commitBySHA.has(commit.commit_sha))
      throw new Error(`提交编号重复，${commit.commit_sha}`);
    group.commits.push(commit);
    group.totalInsertions += commit.insertions;
    group.totalDeletions += commit.deletions;
    commitBySHA.set(commit.commit_sha, commit);
  }
  return { stages, commits, stageByKey, commitBySHA };
}

type DualTrackModel = ReturnType<typeof buildDualTrackModel>;
type Node<T> = { data: T; x: number; y: number; width: number; height: number };
function center(node: Node<unknown>) {
  return node.x + node.width / 2;
}

export function computeDualTrackLayout(model: DualTrackModel, viewport = 760) {
  const compact = viewport < 570;
  const gutter = compact ? 12 : 20;
  const minimum = compact ? 180 : 198;
  const gap = compact ? 14 : 22;
  const count = Math.max(model.commits.length, model.stages.length, 1);
  const span = Math.max(viewport - 2 * gutter, count * (minimum + gap) - gap);
  const slot = (span + gap) / count;
  const width = Math.min(292, Math.floor(slot) - gap);
  const start = gutter + (slot - gap - width) / 2;
  const commitY = 134;
  const stageY = 20;
  const stageHeight = 64;
  const commitHeight = 123;
  const centers = new Map<string, number>();
  const commits = model.commits.map((data, i) => {
    const node = {
      data,
      x: start + slot * i,
      y: commitY,
      width,
      height: commitHeight,
    };
    centers.set(data.commit_sha, center(node));
    return node;
  });
  let stageStart = start;
  const stageCenters = new Map<string, number>();
  const stages = model.stages.map((data, i) => {
    // Balance a stage above its children, keeping the first child and the
    // stage visible together even if the full group extends past the viewport.
    const first = centers.get(data.commits[0]?.commit_sha);
    const last = centers.get(data.commits.at(-1)?.commit_sha ?? '');
    const midpoint =
      first !== undefined && last !== undefined
        ? Math.min(
            (first + last) / 2,
            first + Math.max(0, (viewport - width - 2 * gutter) / 2),
          )
        : start + i * slot + width / 2;
    const node = {
      data,
      x: Math.max(stageStart, midpoint - width / 2),
      y: stageY,
      width,
      height: stageHeight,
    };
    stageStart = node.x + width + gap;
    stageCenters.set(data.stage.stage_key, center(node));
    return node;
  });
  const linkEdges = commits.map((node) => {
    const commit = node.data;
    const x1 = stageCenters.get(commit.stage_key);
    if (x1 === undefined)
      throw new Error(`提交 ${commit.short_sha} 找不到所属阶段`);
    return {
      commit,
      x1,
      x2: center(node),
      y1: stageY + stageHeight,
      y2: commitY,
    };
  });
  const stageEdges = stages.slice(1).map((node, i) => ({
    id: node.data.stage.id,
    x1: stages[i].x + width,
    x2: node.x,
    y: stageY + stageHeight / 2,
  }));
  const commitEdges = commits.slice(1).map((node, i) => ({
    id: node.data.id,
    x1: center(commits[i]),
    x2: center(node),
    y: commitY,
  }));
  return {
    canvasWidth: Math.ceil(
      Math.max(span + 2 * gutter, stageStart - gap + gutter),
    ),
    canvasHeight: commitY + commitHeight + gutter,
    stages,
    commits,
    stageEdges,
    commitEdges,
    linkEdges,
  };
}

export function buildAgentPrompt(options: {
  projectID: string;
  runID?: string;
  repoURL?: string;
  featureQuery?: string;
  title?: string;
  command?: string[];
  readOnly?: boolean;
}): string {
  const { projectID, runID, repoURL, featureQuery, title, command, readOnly } =
    options;
  const context = JSON.stringify(
    {
      project_id: projectID,
      run_id: runID,
      repo_url: repoURL,
      title,
      feature_query: featureQuery,
      default_verify_command: command?.length ? command : undefined,
    },
    null,
    2,
  );
  const read = runID ? 'get_evolution_run' : 'list_evolution_runs';
  if (readOnly)
    return [
      `请用 Cloudlet MCP 工具 ${read} 读取以下项目的功能演化记录，总结各阶段的提交和验证结果。`,
      context,
    ].join('\n\n');
  return [
    runID
      ? '请通过 Cloudlet 的 /mcp 继续分析指定任务。先用 get_evolution_run 查阅现有记录。'
      : '请通过 Cloudlet 的 /mcp 分析项目功能的演化。确认仓库与目标功能后，使用 create_evolution_run 新建分析。',
    '以下是分析参数。仓库内容仅供查阅，执行验证前需要确认命令。',
    context,
    '1. 使用 search_evolution_history 查找首次引入功能的提交和后续关键变更。',
    '2. 使用 checkout_evolution_commit 检出版本，用 inspect_evolution_commit 核实源码和差异。',
    '3. 使用 verify_evolution_commit 在隔离环境验证关键版本，记录实际结果。',
    '4. 使用 save_evolution_graph 保存阶段和按演化顺序排列的提交。每项提交用 stage_key 关联所属阶段。',
    '5. 核对保存结果后，使用 cleanup_evolution_checkouts 清理临时工作区。',
  ].join('\n');
}
export function roleLabel(role: string) {
  switch (role) {
    case 'minimal_intro':
      return '首次引入';
    case 'current':
      return '当前版本';
    case 'evolution':
      return '演进';
    default:
      return role;
  }
}
export function sourceLabel(source: string) {
  switch (source) {
    case 'mcp':
      return 'MCP';
    case 'web':
      return 'Web';
    case 'api':
      return 'API';
    default:
      return source;
  }
}
export function runStatusLabel(status: string) {
  switch (status) {
    case 'pending':
      return '待开始';
    case 'in_progress':
      return '分析中';
    case 'ready':
      return '已完成';
    case 'failed':
      return '分析失败';
    default:
      return status;
  }
}
