import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';

const revision = process.argv[2];
assert.match(revision, /^[0-9a-f]{40}([0-9a-f]{24})?$/u);
const git = (...args) => execFileSync('git', args, { encoding: 'utf8' });
const read = (name) => readFileSync(name, 'utf8');
git('merge-base', '--is-ancestor', revision, 'HEAD');
git('diff', '--exit-code', revision, '--', 'go.mod', 'web/package.json');
const backend = JSON.parse(execFileSync('go', ['mod', 'edit', '-json'], { encoding: 'utf8' }));
const frontend = JSON.parse(read('web/package.json'));
const server = [backend.Module.Path, 'Go ' + backend.Go];
const web = ['React ' + frontend.dependencies.react, 'Vite ' + frontend.devDependencies.vite];
const manifest = [...server, ...web, revision];
function checkLines(file, lines) {
  const contents = read(file);
  assert.equal(contents, lines.join('\n') + '\n', file);
  process.stdout.write(contents);
}

switch (process.env.CLOUDLET_TASK_KEY) {
  case 'server':
    checkLines('server.txt', server);
    break;
  case 'web':
    checkLines('web.txt', web);
    break;
  case 'revision':
    checkLines('revision.txt', [revision]);
    break;
  case 'title':
    assert.match(read('title.txt'), /^(构建档案|交付清单)\n$/u);
    process.stdout.write(read('title.txt'));
    break;
  case 'manifest':
    checkLines('manifest.txt', manifest);
    break;
  case 'publish': {
    checkLines('manifest.txt', manifest);
    const html = read('public/index.html');
    for (const value of [read('title.txt').trim(), ...manifest]) {
      assert.ok(html.includes(value), '首页缺少 ' + value);
    }
    process.stdout.write(html);
    break;
  }
  default:
    throw new Error('未知的报告任务 ' + process.env.CLOUDLET_TASK_KEY);
}
