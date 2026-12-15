import {
  Check,
  ChevronDown,
  Clock,
  GitCommitHorizontal,
  Layers,
  ListTree,
  Terminal,
  X,
} from 'lucide-react';
import { date } from '../work/labels';
import type { EvolutionCommit, EvolutionRunDetail } from './evolution.client';
import { roleLabel, type StageMetrics } from './evolution.rules';
import s from './evolution.module.css';

type Verification = EvolutionRunDetail['verifications'][number];

export function LineChanges({
  insertions,
  deletions,
}: {
  insertions: number;
  deletions: number;
}) {
  return (
    <span className={s.diff}>
      <span aria-label={`新增 ${insertions} 行`}>+{insertions}</span>
      <span aria-label={`删除 ${deletions} 行`}>−{deletions}</span>
    </span>
  );
}

function Outcome({ value }: { value: Verification }) {
  const valid = value.status === 'passed';
  const timeout = value.status === 'timed_out';
  const Icon = timeout ? Clock : valid ? Check : X;
  return (
    <span className={s.outcome} data-result={value.status}>
      <Icon size={14} />
      {timeout ? '验证超时' : valid ? '验证通过' : '验证未通过'}
    </span>
  );
}

export function StageDetail({
  group,
  index,
  showCommit,
}: {
  group: StageMetrics;
  index: number;
  showCommit: (sha: string) => void;
}) {
  const { stage, commits } = group;
  return (
    <section className={s.stageDetail} aria-label="阶段详情">
      <div className={s.description}>
        <span className={s.kind}>
          <Layers size={16} />第 {index + 1} 阶段
        </span>
        <h3>{stage.title}</h3>
        {stage.goal && <p>{stage.goal}</p>}
        {stage.summary && <p>{stage.summary}</p>}
      </div>
      <div>
        <h4 className={s.sectionTitle}>
          关联提交（{commits.length}）
          <LineChanges
            insertions={group.totalInsertions}
            deletions={group.totalDeletions}
          />
        </h4>
        {commits.map((c) => (
          <button
            key={c.id}
            type="button"
            className={s.linked}
            onClick={() => showCommit(c.commit_sha)}
          >
            <code>{c.short_sha}</code>
            <span>{c.subject}</span>
            {c.latest_verification ? (
              <Outcome value={c.latest_verification} />
            ) : (
              <span className={s.pending}>未验证</span>
            )}
          </button>
        ))}
      </div>
    </section>
  );
}

export function CommitDetail({
  commit,
  group,
  history,
  showStage,
}: {
  commit: EvolutionCommit;
  group: StageMetrics;
  history: Verification[];
  showStage: () => void;
}) {
  const checks = history.toSorted(
    (a, b) => Date.parse(b.created_at) - Date.parse(a.created_at),
  );
  if (
    commit.latest_verification &&
    !checks.some((v) => v.id === commit.latest_verification?.id)
  ) {
    checks.unshift(commit.latest_verification);
  }
  return (
    <section aria-label="提交详情">
      <div className={s.commitMeta}>
        <button type="button" onClick={showStage}>
          <Layers size={14} />
          {group.stage.title}
        </button>
        <GitCommitHorizontal size={16} />
        {roleLabel(commit.role)}
        {commit.author && <span>{commit.author}</span>}
        {commit.committed_at && (
          <time dateTime={commit.committed_at}>
            {date(commit.committed_at)}
          </time>
        )}
      </div>
      <h3>{commit.subject}</h3>
      <code className={s.sha}>{commit.commit_sha}</code>
      {commit.change_summary && (
        <p className={s.explanation}>{commit.change_summary}</p>
      )}
      <div className={s.commitDetail}>
        <div>
          <h4 className={s.sectionTitle}>
            <ListTree size={16} />
            变更文件（{commit.files_changed}）
            <LineChanges
              insertions={commit.insertions}
              deletions={commit.deletions}
            />
          </h4>
          {commit.diff_files.map((f) => (
            <div key={f.path} className={s.file}>
              <code>{f.path}</code>
              <LineChanges {...f} />
            </div>
          ))}
          {commit.files_changed === 0 && (
            <p className={s.muted}>没有文件变更</p>
          )}
          {commit.files_changed > commit.diff_files.length && (
            <p className={s.muted}>显示前 {commit.diff_files.length} 个文件</p>
          )}
        </div>
        <div>
          <h4 className={s.sectionTitle}>
            <Terminal size={16} />
            隔离验证（{checks.length}）
          </h4>
          {checks.length === 0 && <p className={s.muted}>尚未验证这次提交</p>}
          {checks.map((v, i) => (
            <details className={s.check} key={v.id} open={i === 0}>
              <summary>
                <Outcome value={v} /> <span>退出码 {v.exit_code}</span>{' '}
                <span>{v.duration_ms} ms</span>
                <ChevronDown size={14} />
              </summary>
              <div className={s.log}>
                <code>
                  {v.command
                    .map((arg) => (/\s/u.test(arg) ? JSON.stringify(arg) : arg))
                    .join(' ')}
                </code>
                {v.output ? <pre>{v.output}</pre> : <p>命令没有输出</p>}
                {v.truncated && <p>仅保留了部分输出。</p>}
              </div>
              <time dateTime={v.created_at}>验证于 {date(v.created_at)}</time>
            </details>
          ))}
        </div>
      </div>
    </section>
  );
}
