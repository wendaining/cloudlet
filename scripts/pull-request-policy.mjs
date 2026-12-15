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

export function stackIssueNumber(body) {
  const references = [...body.matchAll(/^Closes #([1-9]\d*)[ \t]*$/gmu)];
  assert.equal(references.length, 1, '需要用单独一行 Closes #编号 指定唯一的主任务');
  const number = Number(references[0][1]);
  assert(Number.isSafeInteger(number), 'Closes 需要有效的任务编号');
  return number;
}

export function parentBranch(branch, bases, visited) {
  assert(!visited.has(branch), `堆叠 PR 在 ${branch} 形成循环`);
  assert.equal(bases.length, 1, `分支 ${branch} 必须对应本仓库唯一的开放 PR`);
  visited.add(branch);
  return bases[0];
}

export function validatePullRequestPolicy(pullRequest, stackIssue) {
  assert(pullRequest, 'PR 不存在');
  const pullRequestLabels = pullRequest.labels.nodes.map(label => label.name);
  let linkedIssues = pullRequest.closingIssuesReferences.nodes;
  if (pullRequest.baseRefName !== 'master') {
    assert(!pullRequest.isCrossRepository, '堆叠 PR 的分支必须在本仓库');
    assert(stackIssue && stackIssue.number === stackIssueNumber(pullRequest.body), '堆叠 PR 的关联任务不符');
    assert(linkedIssues.length === 0 || (linkedIssues.length === 1 && linkedIssues[0].number === stackIssue.number),
      '堆叠 PR 只能关联一个任务');
    linkedIssues = [stackIssue];
  }
  const pullRequestAssignees = pullRequest.assignees.nodes.map(assignee => assignee.login).sort();
  const requiresTask = !isDependabotPullRequest(pullRequest) || linkedIssues.length > 0;

  assert.match(pullRequest.title, pullRequestTitlePattern, 'PR 标题必须使用 Conventional Commits');
  if (requiresTask) {
    assert(linkedIssues.length > 0, 'PR 必须关联一个会关闭的任务 Issue');
  }
  assert.equal(labelsWithPrefix(pullRequestLabels, 'type:').length, 1, 'PR 必须有一个 type 标签');
  assert(labelsWithPrefix(pullRequestLabels, 'area:').length > 0, 'PR 至少需要一个 area 标签');

  if (!requiresTask) return;
  for (const linked of linkedIssues) {
    validateTask({ state: linked.state.toLowerCase(), labels: linked.labels.nodes });
  }
  let issue = linkedIssues[0];
  if (linkedIssues.length > 1) {
    const primary = stackIssueNumber(pullRequest.body);
    issue = linkedIssues.find(task => task.number === primary);
    assert(issue, `主任务 #${primary} 必须在关联列表中`);
  }
  const issueAssignees = issue.assignees.nodes.map(assignee => assignee.login).sort();
  assert.deepEqual(pullRequestAssignees, issueAssignees, 'PR 与关联任务的负责人必须一致');
}
