import assert from 'node:assert/strict';
import { parentBranch, stackIssueNumber, validatePullRequestPolicy } from './pull-request-policy.mjs';

const token = process.env.GITHUB_TOKEN;
const repository = process.env.GITHUB_REPOSITORY;
const pullRequestNumber = Number(process.env.PULL_REQUEST_NUMBER);

assert(token, '缺少 GITHUB_TOKEN');
assert(repository, '缺少 GITHUB_REPOSITORY');
assert(Number.isInteger(pullRequestNumber) && pullRequestNumber > 0, '缺少有效的 PR 编号');

const [owner, name, extra] = repository.split('/');
assert(owner && name && !extra, 'GITHUB_REPOSITORY 必须使用 owner/repo 格式');

async function readRepository(parameters, fields, variables) {
  const response = await fetch('https://api.github.com/graphql', {
    method: 'POST',
    headers: {
      Accept: 'application/vnd.github+json',
      Authorization: `Bearer ${token}`,
      'Content-Type': 'application/json',
      'User-Agent': 'cloudlet-pr-policy',
    },
    body: JSON.stringify({
      query: `query PullRequestPolicy($owner: String!, $name: String!, ${parameters}) {
        repository(owner: $owner, name: $name) { ${fields} }
      }`,
      variables: { owner, name, ...variables },
    }),
  });
  if (!response.ok) throw new Error(`读取 PR 失败: HTTP ${response.status} ${await response.text()}`);
  const payload = await response.json();
  if (payload.errors?.length) throw new Error(payload.errors.map(error => error.message).join('\n'));
  assert(payload.data?.repository, `无法读取仓库 ${repository}`);
  return payload.data.repository;
}

const metadata = `
  assignees(first: 20) { nodes { login } }
  labels(first: 50) { nodes { name } }
`;
const task = `number state ${metadata}`;
const { pullRequest } = await readRepository('$number: Int!', `
  pullRequest(number: $number) {
    title body baseRefName headRefName isCrossRepository
    author { login }
    ${metadata}
    closingIssuesReferences(first: 100) {
      nodes { ${task} }
      pageInfo { hasNextPage endCursor }
    }
  }
`, { number: pullRequestNumber });
assert(pullRequest, `PR #${pullRequestNumber} 不存在`);

const links = pullRequest.closingIssuesReferences;
while (links.pageInfo.hasNextPage) {
  const page = await readRepository('$number: Int!, $after: String!', `
    pullRequest(number: $number) {
      closingIssuesReferences(first: 100, after: $after) {
        nodes { ${task} }
        pageInfo { hasNextPage endCursor }
      }
    }
  `, { number: pullRequestNumber, after: links.pageInfo.endCursor });
  const next = page.pullRequest.closingIssuesReferences;
  links.nodes.push(...next.nodes);
  links.pageInfo = next.pageInfo;
}

let stackIssue;
if (pullRequest.baseRefName !== 'master') {
  const visited = new Set([pullRequest.headRefName]);
  let branch = pullRequest.baseRefName;
  while (branch !== 'master') {
    const { pullRequests } = await readRepository('$branch: String!', `
      pullRequests(headRefName: $branch, states: [OPEN], first: 100) {
        pageInfo { hasNextPage }
        nodes { headRefName baseRefName isCrossRepository }
      }
    `, { branch });
    assert(!pullRequests.pageInfo.hasNextPage, `分支 ${branch} 的开放 PR 过多，无法核实父分支`);
    const bases = pullRequests.nodes
      .filter(pr => !pr.isCrossRepository && pr.headRefName === branch)
      .map(pr => pr.baseRefName);
    branch = parentBranch(branch, bases, visited);
  }
  // GitHub only resolves closing keywords for pull requests targeting the default branch.
  const number = stackIssueNumber(pullRequest.body);
  const { issue } = await readRepository('$number: Int!', `issue(number: $number) { ${task} }`, { number });
  assert(issue, `关联任务 #${number} 不存在`);
  stackIssue = issue;
}
validatePullRequestPolicy(pullRequest, stackIssue);
console.log(`PR #${pullRequestNumber} 策略检查通过`);
