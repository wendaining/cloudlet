import assert from 'node:assert/strict';
import { validateTask } from './issue-task.mjs';

const pullRequestTitlePattern =
  /^(build|chore|ci|docs|feat|fix|perf|refactor|revert|style|test)(\([a-z0-9./-]+\))?: .+$/u;

function labelsWithPrefix(labels, prefix) {
  return labels.filter(label => label.startsWith(prefix));
}

export function isDependabotPullRequest(pullRequest) {
  return /^(?:app\/)?dependabot(?:\[bot\])?$/u.test(pullRequest.author?.login ?? '');
}

// Dependabot opens dependency updates without a closing task. Keep the target,
// title and label checks, but do not require a linked task or matching assignee
// for those PRs. If a Dependabot PR does link a task, validate it normally.
export function validatePullRequestPolicy(pullRequest) {
  assert(pullRequest, 'PR 不存在');
  const pullRequestLabels = pullRequest.labels.nodes.map(label => label.name);
  const linkedIssues = pullRequest.closingIssuesReferences.nodes;
  const pullRequestAssignees = pullRequest.assignees.nodes.map(assignee => assignee.login).sort();
  const requiresTask = !isDependabotPullRequest(pullRequest) || linkedIssues.length > 0;

  assert.equal(pullRequest.baseRefName, 'master', 'PR 必须指向 master');
  assert.match(pullRequest.title, pullRequestTitlePattern, 'PR 标题必须使用 Conventional Commits');
  if (requiresTask) {
    assert.equal(linkedIssues.length, 1, 'PR 必须关联一个会关闭的任务 Issue');
  }
  assert.equal(labelsWithPrefix(pullRequestLabels, 'type:').length, 1, 'PR 必须有一个 type 标签');
  assert(labelsWithPrefix(pullRequestLabels, 'area:').length > 0, 'PR 至少需要一个 area 标签');

  if (!requiresTask) return;
  const issue = linkedIssues[0];
  const issueAssignees = issue.assignees.nodes.map(assignee => assignee.login).sort();
  validateTask({ state: issue.state.toLowerCase(), labels: issue.labels.nodes });
  assert.deepEqual(pullRequestAssignees, issueAssignees, 'PR 与关联任务的负责人必须一致');
}
