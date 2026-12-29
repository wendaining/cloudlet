import { execFileSync } from 'node:child_process';
import { copyFileSync, mkdirSync, mkdtempSync, realpathSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { quote } from 'shell-quote';
import { z } from 'zod';
import { root } from './development/config.mjs';

const [link, email] = process.argv.slice(2);
if (!link || !email || process.argv.length !== 4) {
  throw new Error('用法：node scripts/prepare-build-report.mjs 任务组网址 登录邮箱');
}
const url = new URL(link);
const local = ['localhost', '127.0.0.1', '[::1]'].includes(url.hostname);
if (url.username || url.password || !(url.protocol === 'https:' || (local && url.protocol === 'http:'))) {
  throw new Error('请使用工作台的 HTTPS 地址或本机开发地址');
}
const route = new URLPattern({ pathname: '/projects/:project' }).exec(url);
const project = route?.pathname.groups.project;
const plan = url.searchParams.get('plan');
if (!z.uuid().safeParse(project).success || !z.uuid().safeParse(plan).success) {
  throw new Error('请在任务板选中要执行的任务组，再复制浏览器中的完整网址');
}
if (!z.email().safeParse(email).success) throw new Error('请提供分派任务时的登录邮箱');

const cli = join(root, 'bin', 'cloudlet');
execFileSync(cli, ['agent', 'watch', '--help']);
execFileSync('codex', ['login', 'status']);
const directory = realpathSync(mkdtempSync(join(tmpdir(), 'cloudlet-report-')));
const source = join(directory, 'source');
const trees = join(directory, 'worktrees');
const git = (...args) => execFileSync('git', ['-C', source, ...args], { encoding: 'utf8' }).trim();
mkdirSync(join(source, 'web'), { recursive: true });
for (const file of ['go.mod', 'web/package.json']) {
  copyFileSync(join(root, file), join(source, file));
}
git('init', '-q');
git('add', 'go.mod', 'web/package.json');
git('commit', '-qm', 'build: collect inputs for the project report');
const revision = git('rev-parse', 'HEAD');
const site = 'release-' + plan.slice(0, 12);
const watch = [
  cli, 'agent', 'watch', '--endpoint', url.origin, '--project', project,
  '--email', email, '--plan', plan, '--workspace', source, '--worktrees', trees,
  '--parallel', '2', '--sandbox', 'workspace-write', '--timeout', '2h',
];
const verify = ['--', 'node', join(root, 'scripts', 'verify-build-report.mjs'), revision];
const preview = ['--preview-task', 'publish', '--preview-dir', 'public', '--preview-site', site, '--preview-contains', revision];
console.log('核对输入版本', revision);
console.log('任务工作树', trees);
console.log('分别在两个终端运行以下命令，输入 Cloudlet 密码。');
console.log(quote([...watch, '--name', 'build', ...verify]));
console.log(quote([...watch, '--name', 'report', ...preview, ...verify]));
