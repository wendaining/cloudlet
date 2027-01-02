import { randomUUID } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { z } from 'zod';

const [endpoint, existing] = process.argv.slice(2);
const origin = new URL(endpoint);
if (origin.origin !== endpoint || !(origin.protocol === 'https:' ||
  (origin.protocol === 'http:' && ['127.0.0.1', 'localhost', '[::1]'].includes(origin.hostname)))) {
  throw new Error('请使用 HTTPS 或本机回环地址');
}
const cookie = process.env.CLOUDLET_COOKIE;
if (!cookie) throw new Error('请设置 CLOUDLET_COOKIE');
const plan = JSON.parse(await readFile(new URL('../docs/vote-plan.json', import.meta.url), 'utf8'));
const source = await readFile(new URL('../examples/vote/counter.mjs', import.meta.url), 'utf8');
async function post(path, data, headers = {}) {
  const response = await fetch(origin.origin + '/api/v1' + path, {
    method: 'POST', redirect: 'error',
    headers: { 'Content-Type': 'application/json', Cookie: cookie, ...headers },
    body: JSON.stringify(data),
  });
  if (!response.ok) throw new Error(path + ' HTTP ' + response.status + ' ' + await response.text());
  return response.json();
}
const project = z.uuid().parse(existing ?? (await post('/projects', { name: 'Cloudlet 校园投票' })).id);
const root = '/projects/' + project;
if (!existing) {
  console.error('项目编号', project);
  await post(root + '/workers/vote/deployments', {
    module: source, compatibility_date: '2026-10-12', hostname: 'vote-' + project + '.localhost',
    durable_objects: [{ class_name: 'Poll', bindings: ['POLLS'] }],
  }, { 'Idempotency-Key': 'campus-vote-' + project });
}
const group = await post(root + '/plans', { ...plan, request_id: randomUUID() });
console.log(JSON.stringify({ project, plan: group.plan.id, url: root + '?view=plans&plan=' + group.plan.id }));
