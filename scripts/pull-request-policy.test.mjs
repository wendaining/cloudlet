import assert from 'node:assert/strict';
import test from 'node:test';
import { isDependabotPullRequest, validatePullRequestPolicy } from './pull-request-policy.mjs';

function taskIssue(overrides = {}) {
  return {
    number: 302,
    state: 'OPEN',
    labels: {
      nodes: [
        { name: 'type:task' },
        { name: 'area:automation' },
        { name: 'priority:p2' },
        { name: 'status:in-progress' },
      ],
    },
    assignees: { nodes: [{ login: 'xswt442-cmd' }] },
    ...overrides,
  };
}

function pullRequest(overrides = {}) {
  return {
    title: 'chore(deps): bump example from 1.0.0 to 1.0.1',
    baseRefName: 'master',
    author: { login: 'Mavscholangki' },
    labels: { nodes: [{ name: 'type:task' }, { name: 'area:automation' }] },
    assignees: { nodes: [{ login: 'xswt442-cmd' }] },
    closingIssuesReferences: { nodes: [taskIssue()] },
    ...overrides,
  };
}

test('普通 PR 通过关联任务与元数据检查', () => {
  assert.doesNotThrow(() => validatePullRequestPolicy(pullRequest()));
});

test('普通 PR 缺少关联任务仍然失败', () => {
  assert.throws(
    () => validatePullRequestPolicy(pullRequest({ closingIssuesReferences: { nodes: [] } })),
    /PR 必须关联一个会关闭的任务 Issue/,
  );
});

test('普通 PR 与关联任务负责人不一致时失败', () => {
  assert.throws(
    () => validatePullRequestPolicy(pullRequest({ assignees: { nodes: [{ login: 'someone-else' }] } })),
    /PR 与关联任务的负责人必须一致/,
  );
});

test('Dependabot PR 未关联任务时通过', () => {
  assert.doesNotThrow(() =>
    validatePullRequestPolicy(
      pullRequest({
        author: { login: 'dependabot' },
        assignees: { nodes: [{ login: 'wendaining' }] },
        closingIssuesReferences: { nodes: [] },
      }),
    ),
  );
});

test('Dependabot PR 仍校验标题', () => {
  assert.throws(
    () =>
      validatePullRequestPolicy(
        pullRequest({
          author: { login: 'dependabot' },
          title: 'bump example',
          closingIssuesReferences: { nodes: [] },
        }),
      ),
    /PR 标题必须使用 Conventional Commits/,
  );
});

test('Dependabot PR 仍校验 area 标签', () => {
  assert.throws(
    () =>
      validatePullRequestPolicy(
        pullRequest({
          author: { login: 'dependabot' },
          labels: { nodes: [{ name: 'type:task' }] },
          closingIssuesReferences: { nodes: [] },
        }),
      ),
    /PR 至少需要一个 area 标签/,
  );
});

test('Dependabot PR 关联任务时仍校验任务状态', () => {
  assert.throws(
    () =>
      validatePullRequestPolicy(
        pullRequest({
          author: { login: 'dependabot' },
          closingIssuesReferences: { nodes: [taskIssue({ state: 'CLOSED' })] },
        }),
      ),
    /任务必须是开放的 Issue/,
  );
});

test('按 PR 作者识别 Dependabot', () => {
  assert.equal(isDependabotPullRequest({ author: { login: 'dependabot' } }), true);
  assert.equal(isDependabotPullRequest({ author: { login: 'dependabot[bot]' } }), true);
  assert.equal(isDependabotPullRequest({ author: { login: 'app/dependabot' } }), true);
  assert.equal(isDependabotPullRequest({ author: { login: 'wendaining' } }), false);
});
