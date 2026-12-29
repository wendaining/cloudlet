import { useState } from 'react';
import { Checkbox, Select, Typography } from 'antd';
import { ExecutorList } from './work/Executors';
import type { Plan } from './work/api';
import type { Workspace } from './work/hooks';
import styles from './shell.module.css';

export default function Connect({
  workspace,
  initial,
  plan,
}: {
  workspace: Workspace;
  initial: string;
  plan?: Plan;
}) {
  const [agent, select] = useState(initial);
  return (
    <>
      {plan ? (
        <Select
          aria-label="任务组执行端"
          value={agent}
          onChange={select}
          style={{ width: '100%' }}
          options={plan.agents.map((value) => ({ value, label: value }))}
        />
      ) : (
        <ExecutorList workspace={workspace} agent={agent} select={select} />
      )}
      <Command
        key={agent}
        projectID={workspace.project.id}
        email={workspace.session.user.email}
        agent={agent}
        plan={plan}
      />
    </>
  );
}

function Command({
  projectID,
  email,
  agent,
  plan,
}: {
  projectID: string;
  email: string;
  agent: string;
  plan?: Plan;
}) {
  const [write, setWrite] = useState(false);
  const [allPlans, setAllPlans] = useState(false);
  const [parallel, setParallel] = useState(plan?.max_parallel ?? 2);
  const grouped = !!plan || allPlans;
  const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
  const line = [
    'cloudlet agent watch',
    `--endpoint ${quote(location.origin)}`,
    `--project ${projectID}`,
    `--email ${quote(email)}`,
    `--name ${quote(agent)} --workspace "$PWD"`,
    ...(grouped
      ? [
          (plan ? `--plan ${plan.id}` : '--all-plans') +
            ` --parallel ${parallel}`,
          '--worktrees "$PWD/../cloudlet-worktrees"',
        ]
      : []),
    ...(write ? ['--sandbox workspace-write'] : []),
    '-- go test ./...',
  ].join(' \\\n  ');
  return (
    <div className={styles.connect}>
      <p>
        登录 Codex，进入 Git 工作目录。把 <code>go test ./...</code>{' '}
        换成项目的验收命令。
      </p>
      <div className={styles.options}>
        {!plan && (
          <Checkbox
            checked={allPlans}
            onChange={(e) => setAllPlans(e.target.checked)}
          >
            只领取项目中已有和新建的任务组
          </Checkbox>
        )}
        {grouped && (
          <Select
            aria-label="本机并发上限"
            prefix="本机并发上限"
            value={parallel}
            onChange={setParallel}
            options={Array.from({ length: 32 }, (_, index) => ({
              value: index + 1,
              label: String(index + 1),
            }))}
          />
        )}
        <Checkbox
          checked={write}
          onChange={(event) => setWrite(event.target.checked)}
        >
          允许 Codex 修改工作目录
        </Checkbox>
      </div>
      <Typography.Paragraph
        className={styles.command}
        copyable={{ text: line, tooltips: ['复制命令', '已复制'] }}
      >
        <code>{line}</code>
      </Typography.Paragraph>
      {grouped ? (
        <p>
          {plan ? `为「${plan.title}」` : `为项目中分派给 ${agent} 的任务组`}
          启动最多 {parallel} 个进程。每项任务使用独立的本地分支。
          {write && '通过验收的修改会提交到任务分支。'}
          下游从同一仓库合并已验收的提交。
        </p>
      ) : (
        <p>
          在终端执行命令并输入 Cloudlet 密码。分派任务时选择 <b>{agent}</b>。
        </p>
      )}
    </div>
  );
}
