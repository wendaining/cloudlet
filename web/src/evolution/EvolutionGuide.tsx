import { useState } from 'react';
import { Alert, Button, Card, Space, Typography } from 'antd';
import { buildAgentPrompt } from './evolution.rules';
import styles from './evolution.module.css';

type Props = {
  projectID: string;
  runID?: string;
  repoURL?: string;
  featureQuery?: string;
};

export function EvolutionGuide({
  projectID,
  runID,
  repoURL,
  featureQuery,
}: Props) {
  const [copied, setCopied] = useState(false);
  const prompt = buildAgentPrompt({ projectID, runID, repoURL, featureQuery });

  const copyPrompt = async () => {
    try {
      await navigator.clipboard.writeText(prompt);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };

  return (
    <Card
      title="Agent / MCP 协同指引（平台不内置 LLM，外部 Agent 通过 /mcp 直连写入）"
      className={styles.section}
      extra={
        <Button onClick={() => void copyPrompt()}>
          {copied ? '已复制指引' : '复制 Agent 提示词'}
        </Button>
      }
    >
      <Space direction="vertical" style={{ width: '100%' }} size="middle">
        <Typography.Paragraph style={{ marginBottom: 0 }}>
          本地运行且已连接 Cloudlet <Typography.Text code>/mcp</Typography.Text>{' '}
          的 Agent（如 Claude
          Code、Codex、Antigravity）无需先在前端建任务，直接调用{' '}
          <Typography.Text code>create_evolution_run</Typography.Text>{' '}
          等工具即可把结果写入本页。
        </Typography.Paragraph>
        <pre className={styles.promptPre}>{prompt}</pre>
        {copied ? (
          <Alert type="success" title="已复制到剪贴板" role="status" />
        ) : null}
      </Space>
    </Card>
  );
}
