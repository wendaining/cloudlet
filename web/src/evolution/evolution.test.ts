import { describe, expect, it } from 'vitest';
import {
  buildAgentPrompt,
  buildDualTrackModel,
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
  });

  it('parses verification commands and builds dual-track 1-to-N model', () => {
    expect(parseVerifyCommand('  sh   router.sh  ')).toEqual([
      'sh',
      'router.sh',
    ]);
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
          latest_verification: {
            id: 'v1',
            project_id: 'p1',
            run_id: 'r1',
            commit_sha: '1111111111111111111111111111111111111111',
            command: ['go', 'test'],
            status: 'passed',
            exit_code: 0,
            duration_ms: 120,
            output: 'ok',
            truncated: false,
            created_at: '2026-12-03T00:00:00Z',
          },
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

    expect(model.stages.map((s) => s.stage.stage_key)).toEqual([
      'minimal',
      'hardening',
    ]);
    expect(model.stages[0].passedVerifications).toBe(1);
    expect(model.stages[1].commits).toHaveLength(2);
    expect(model.stages[1].totalInsertions).toBe(13);
    expect(model.stages[1].totalDeletions).toBe(2);
    expect(model.links).toHaveLength(3);
    expect(model.links[2]).toMatchObject({
      stageKey: 'hardening',
      shortSHA: '3333333',
      stageIndex: 1,
      commitIndex: 2,
    });

    expect(buildAgentPrompt({ projectID: 'p1', runID: 'r1' })).toContain(
      'search_evolution_history',
    );
    expect(buildAgentPrompt({ projectID: 'p1' })).toContain(
      'create_evolution_run',
    );
  });
});
