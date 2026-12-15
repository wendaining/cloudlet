import assert from 'node:assert/strict';
import test from 'node:test';
import { isDependabotPullRequest, parentBranch, stackIssueNumber, validatePullRequestPolicy } from './pull-request-policy.mjs';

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

test('集成 PR 从单独一行的 Closes 确认主任务，逐项检查各层状态', () => {
  const related = taskIssue({ number: 303, assignees: { nodes: [{ login: 'wendaining' }] } });
  const integrated = (issue, body = 'Closes #302\nFixes #303') => pullRequest({
    body, closingIssuesReferences: { nodes: [issue, taskIssue()] },
  });
  assert.doesNotThrow(() => validatePullRequestPolicy(integrated(related)));
  assert.throws(() => validatePullRequestPolicy(integrated({ ...related, state: 'CLOSED' })), /开放的 Issue/);
  assert.throws(() => validatePullRequestPolicy(integrated({ ...related, labels: { nodes: [] } })), /type 标签/);
  assert.throws(() => validatePullRequestPolicy(integrated(related, 'Closes #301\nFixes #303')), /主任务/);
  assert.throws(() => validatePullRequestPolicy(integrated(related, 'Closes #303\nFixes #302')), /负责人/);
  assert.throws(() => validatePullRequestPolicy(integrated(related, 'Closes #302\nCloses #303')), /Closes/);
});

test('非默认分支的子 PR 保留一项明确任务', () => {
  const child = pullRequest({ baseRefName: 'feature/integration', body: 'Closes #302' });
  assert.doesNotThrow(() => validatePullRequestPolicy(child, taskIssue()));
  child.closingIssuesReferences.nodes.push(taskIssue({ number: 303 }));
  assert.throws(() => validatePullRequestPolicy(child, taskIssue()), /只能关联一个/);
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

test('堆叠 PR 从单独一行读取唯一的本仓库任务', () => {
  assert.equal(stackIssueNumber('## 关联任务\r\n\r\nCloses #339\r\n'), 339);
  for (const body of ['Closes #0', 'Closes #2\nCloses #3', 'Closes owner/repo#2', '关联 #2', 'Closes #2 and #3']) {
    assert.throws(() => stackIssueNumber(body), /Closes/);
  }
});

test('审查分支只能经唯一的本仓库父分支到达 master', () => {
  const visited = new Set(['feature/c']);
  assert.equal(parentBranch('feature/b', ['feature/a'], visited), 'feature/a');
  assert.equal(parentBranch('feature/a', ['master'], visited), 'master');
  assert.throws(() => parentBranch('feature/b', ['feature/c'], visited), /循环/);
  assert.throws(() => parentBranch('feature/x', [], visited), /唯一/);
  assert.throws(() => parentBranch('feature/y', ['feature/a', 'master'], visited), /唯一/);
});
