import assert from 'node:assert/strict';
import { validatePullRequestPolicy } from './pull-request-policy.mjs';

const token = process.env.GITHUB_TOKEN;
const repository = process.env.GITHUB_REPOSITORY;
const pullRequestNumber = Number(process.env.PULL_REQUEST_NUMBER);

assert(token, '缺少 GITHUB_TOKEN');
assert(repository, '缺少 GITHUB_REPOSITORY');
assert(Number.isInteger(pullRequestNumber) && pullRequestNumber > 0, '缺少有效的 PR 编号');

const [owner, name, extra] = repository.split('/');
assert(owner && name && !extra, 'GITHUB_REPOSITORY 必须使用 owner/name 格式');

const response = await fetch('https://api.github.com/graphql', {
  method: 'POST',
  headers: {
    Accept: 'application/vnd.github+json',
    Authorization: `Bearer ${token}`,
    'Content-Type': 'application/json',
    'User-Agent': 'cloudlet-pr-policy',
  },
  body: JSON.stringify({
    query: `
      query PullRequestPolicy($owner: String!, $name: String!, $number: Int!) {
        repository(owner: $owner, name: $name) {
          pullRequest(number: $number) {
            title
            baseRefName
            author {
              login
            }
            assignees(first: 20) {
              nodes { login }
            }
            labels(first: 50) {
              nodes { name }
            }
            closingIssuesReferences(first: 10) {
              nodes {
                number
                state
                assignees(first: 20) {
                  nodes { login }
                }
                labels(first: 50) {
                  nodes { name }
                }
              }
            }
          }
        }
      }
    `,
    variables: {
      owner,
      name,
      number: pullRequestNumber,
    },
  }),
});

if (!response.ok) {
  throw new Error(`读取 PR 失败: HTTP ${response.status} ${await response.text()}`);
}

const payload = await response.json();
if (payload.errors?.length) {
  throw new Error(`读取 PR 失败: ${payload.errors.map(error => error.message).join('; ')}`);
}

const pullRequest = payload.data?.repository?.pullRequest;
assert(pullRequest, `PR #${pullRequestNumber} 不存在`);

validatePullRequestPolicy(pullRequest);

console.log(`PR #${pullRequestNumber} 策略检查通过`);
