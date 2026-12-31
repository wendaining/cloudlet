import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { copyFileSync, createReadStream, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { extname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const [ref, input, output] = process.argv.slice(2);
assert(ref && input && output && process.argv.length === 5,
  '用法 node scripts/compare-context.mjs <基线提交> <语料.jsonl> <报告.json>');

const root = fileURLToPath(new URL('../', import.meta.url));
const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' }).trim();
const base = git('rev-parse', '--verify', '--end-of-options', `${ref}^{commit}`);
const head = git('rev-parse', 'HEAD');
const dirty = git('status', '--porcelain').length > 0;
const go = execFileSync('go', ['version'], { cwd: root, encoding: 'utf8' }).trim();

const temp = realpathSync(mkdtempSync(join(tmpdir(), 'cloudlet-context-')));
const checkout = join(temp, 'base');
const corpus = join(temp, 'turns' + extname(input));
const replay = 'internal/agent/context_replay_test.go';
const runs = 64;

function measure(cwd, name, flags = []) {
  const report = join(temp, name + '.json');
  execFileSync('go', ['test', ...flags, '-count=1', '-run=^$', '-bench=^BenchmarkContextCorpus$',
    `-benchtime=${runs}x`, './internal/agent'], {
    cwd, stdio: 'inherit', env: { ...process.env, CLOUDLET_CORPUS: corpus, CLOUDLET_REPORT: report },
  });
  return JSON.parse(readFileSync(report, 'utf8'));
}

function baseline() {
  git('worktree', 'add', '--quiet', '--detach', checkout, base);
  try {
    // Compile the same measuring code against the two production revisions.
    const overlay = join(temp, 'overlay.json');
    writeFileSync(overlay, JSON.stringify({ Replace: { [join(checkout, replay)]: join(root, replay) } }));
    return measure(checkout, 'baseline', ['-overlay', overlay]);
  } finally {
    git('worktree', 'remove', checkout);
  }
}

try {
  copyFileSync(resolve(input), corpus);
  const hash = createHash('sha256');
  for await (const chunk of createReadStream(corpus)) hash.update(chunk);
  const before = baseline();
  const after = measure(root, 'current');
  const delta = {};
  for (const scenario of ['long', 'tools', 'conflict', 'pressure']) {
    const a = before[scenario];
    const b = after[scenario];
    assert(a.Turns > 0 && a.Turns === b.Turns && a.Tools === b.Tools && a.Replays === runs && b.Replays === runs,
      `${scenario} 两次输入规模不一致`);
    delta[scenario] = {
      passed: b.Passed - a.Passed, trialPassed: b.TrialPassed - a.TrialPassed, rejected: b.Rejected - a.Rejected,
      nsPerPrompt: b.NSPerPrompt - a.NSPerPrompt, bytesPerPrompt: b.BytesPerPrompt - a.BytesPerPrompt,
      allocsPerPrompt: b.AllocsPerPrompt - a.AllocsPerPrompt, cycles: b.Cycles - a.Cycles,
    };
  }
  const report = { base, head, dirty, go, corpusSHA256: hash.digest('hex'), before, after, delta };
  writeFileSync(output, JSON.stringify(report, null, 2) + '\n', { flag: 'wx', mode: 0o600 });
  console.table(delta);
  for (const [scenario, r] of Object.entries(after)) {
    assert.equal(r.Passed + r.TrialPassed, 2 * r.Turns, `${scenario} 未通过检查 ${JSON.stringify(r.Failures)}`);
  }
} finally {
  rmSync(temp, { recursive: true });
}
