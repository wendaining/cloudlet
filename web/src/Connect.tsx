import { useState } from 'react';
import { Checkbox, Typography } from 'antd';
import { ExecutorList } from './work/Executors';
import type { Workspace } from './work/hooks';
import styles from './shell.module.css';

export default function Connect({
  workspace,
  initial,
}: {
  workspace: Workspace;
  initial: string;
}) {
  const [agent, select] = useState(initial);
  return (
    <>
      <ExecutorList workspace={workspace} agent={agent} select={select} />
      <Command
        key={agent}
        projectID={workspace.project.id}
        email={workspace.session.user.email}
        agent={agent}
      />
    </>
  );
}

function Command({
  projectID,
  email,
  agent,
}: {
  projectID: string;
  email: string;
  agent: string;
}) {
  const [write, setWrite] = useState(false);
  const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
  const line = [
    'cloudlet agent watch',
    `--endpoint ${quote(location.origin)}`,
    `--project ${projectID}`,
    `--email ${quote(email)}`,
    `--name ${quote(agent)} --workspace "$PWD"`,
    ...(write ? ['--sandbox workspace-write'] : []),
    '-- go test ./...',
  ].join(' \\\n  ');
  return (
    <div className={styles.connect}>
      <p>
        登录 Codex，进入可信的 Git 工作目录。把 <code>go test ./...</code>{' '}
        换成项目的验收命令。
      </p>
      <Checkbox
        checked={write}
        onChange={(event) => setWrite(event.target.checked)}
      >
        允许 Codex 修改工作目录
      </Checkbox>
      <Typography.Paragraph
        copyable={{ text: line, tooltips: ['复制命令', '已复制'] }}
      >
        <code>{line}</code>
      </Typography.Paragraph>
      <p>
        在终端执行命令并输入 Cloudlet 密码。分派任务时选择 <b>{agent}</b>。
      </p>
    </div>
  );
}
