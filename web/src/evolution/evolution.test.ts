import { describe, expect, it } from 'vitest';
import {
  buildAgentPrompt,
  buildDualTrackModel,
  computeDualTrackLayout,
  parseVerifyCommand,
  validateEvolutionRepoURL,
  validateEvolutionTitle,
} from './evolution.rules';

describe('evolution rules', () => {
  it('validates title and repo URL', () => {
    expect(validateEvolutionTitle('   ')).toBe('请输入演化任务标题');
    expect(validateEvolutionTitle('a'.repeat(121))).toBe(
      '任务标题不能超过 120 个字符',
    );
    expect(validateEvolutionTitle('Gateway 路径演化')).toBeNull();

    expect(
      validateEvolutionRepoURL('https://github.com/wendaining/cloudlet.git'),
    ).toBeNull();
    expect(
      validateEvolutionRepoURL('http://127.0.0.1:8080/repo.git'),
    ).toBeNull();
    expect(validateEvolutionRepoURL('file:///tmp/repo.git')).toBe(
      '仅支持 HTTPS 或本地回环 HTTP Git 仓库地址',
    );
    expect(validateEvolutionRepoURL('http://example.com/repo.git')).toBe(
      '非本地回环地址必须使用 HTTPS',
    );
    expect(
      validateEvolutionRepoURL('https://example.com/path.git?token=secret'),
    ).not.toBeNull();
    expect(
      validateEvolutionRepoURL('https://example.com/\npath.git'),
    ).not.toBeNull();
    expect(
      validateEvolutionRepoURL('https://user:secret@example.com/repo.git'),
    ).not.toBeNull();
  });

  it('builds dual-track 1-to-N model and deterministic non-overlapping DAG layout', () => {
    expect(parseVerifyCommand('["node", "files/test router.mjs"]')).toEqual([
      'node',
      'files/test router.mjs',
    ]);
    expect(() => parseVerifyCommand('["node", ""]')).toThrow();
    expect(() => parseVerifyCommand('["node", 2]')).toThrow();
    expect(() => parseVerifyCommand('node test')).toThrow();
    expect(() =>
      parseVerifyCommand(JSON.stringify(Array(33).fill('node'))),
    ).toThrow();
    expect(parseVerifyCommand('')).toEqual([]);

    const model = buildDualTrackModel({
      stages: [
        {
          id: 's2',
          project_id: 'p1',
          run_id: 'r1',
          stage_key: 'hardening',
          ordinal: 1,
          title: '边界完善',
          summary: '补齐校验与文档',
          goal: '可靠性',
        },
        {
          id: 's1',
          project_id: 'p1',
          run_id: 'r1',
          stage_key: 'minimal',
          ordinal: 0,
          title: '最小原型',
          summary: '核心路径实现',
          goal: '跑通主流程',
        },
      ],
      commits: [
        {
          id: 'c1',
          project_id: 'p1',
          run_id: 'r1',
          ordinal: 0,
          commit_sha: '1111111111111111111111111111111111111111',
          short_sha: '1111111',
          stage_key: 'minimal',
          role: 'minimal_intro',
          subject: 'feat: init',
          author: 'alice',
          change_summary: 'minimal',
          files_changed: 1,
          insertions: 10,
          deletions: 0,
          diff_files: [{ path: 'a.go', insertions: 10, deletions: 0 }],
        },
        {
          id: 'c2',
          project_id: 'p1',
          run_id: 'r1',
          ordinal: 1,
          commit_sha: '2222222222222222222222222222222222222222',
          short_sha: '2222222',
          stage_key: 'hardening',
          role: 'evolution',
          subject: 'fix: check',
          author: 'alice',
          change_summary: 'check',
          files_changed: 1,
          insertions: 8,
          deletions: 2,
          diff_files: [{ path: 'a.go', insertions: 8, deletions: 2 }],
        },
        {
          id: 'c3',
          project_id: 'p1',
          run_id: 'r1',
          ordinal: 2,
          commit_sha: '3333333333333333333333333333333333333333',
          short_sha: '3333333',
          stage_key: 'hardening',
          role: 'current',
          subject: 'docs: readme',
          author: 'alice',
          change_summary: 'docs',
          files_changed: 1,
          insertions: 5,
          deletions: 0,
          diff_files: [{ path: 'README.md', insertions: 5, deletions: 0 }],
        },
      ],
    });

    const layout = computeDualTrackLayout(model);
    const wide = computeDualTrackLayout(model, 960);
    expect(wide.canvasWidth).toBe(960);
    expect(wide.commits[2].x).toBeGreaterThan(620);
    const dense = computeDualTrackLayout(model, 310);
    expect(dense.commits[0].x).toBeLessThan(32);
    expect(dense.stages[0].x + dense.stages[0].width).toBeLessThan(310);
    const updated = buildDualTrackModel({
      stages: [model.stages[1].stage],
      commits: [model.commits[1]],
    });
    expect(updated.stages[0].commits[0].commit_sha).toBe(
      model.commits[1].commit_sha,
    );
    expect(() =>
      buildDualTrackModel({ stages: [], commits: model.commits }),
    ).toThrow('找不到所属阶段');
    expect(() =>
      buildDualTrackModel({
        stages: [model.stages[0].stage, model.stages[0].stage],
        commits: [],
      }),
    ).toThrow('阶段标识重复');
    expect(() =>
      buildDualTrackModel({
        stages: [model.stages[0].stage],
        commits: [model.commits[0], model.commits[0]],
      }),
    ).toThrow('提交编号重复');
    expect(layout.stages).toHaveLength(2);
    expect(layout.commits).toHaveLength(3);
    expect(layout.stageEdges).toHaveLength(1);
    expect(layout.commitEdges).toHaveLength(2);
    expect(layout.linkEdges).toHaveLength(3);
    expect(layout.stages[1].x).toBeGreaterThanOrEqual(
      layout.stages[0].x + layout.stages[0].width,
    );
    const rightmostCommit = layout.commits[layout.commits.length - 1];
    expect(layout.canvasWidth).toBeGreaterThanOrEqual(
      rightmostCommit.x + rightmostCommit.width,
    );

    expect(buildAgentPrompt({ projectID: 'p1', runID: 'r1' })).toContain(
      'search_evolution_history',
    );
    expect(buildAgentPrompt({ projectID: 'p1' })).toContain(
      'create_evolution_run',
    );
  });
});
