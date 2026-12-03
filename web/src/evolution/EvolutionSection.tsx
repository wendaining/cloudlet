import { useQuery } from '@tanstack/react-query';
import {
  Alert,
  Button,
  Card,
  Empty,
  Space,
  Table,
  Tag,
  Typography,
} from 'antd';
import type { TableProps } from 'antd';
import { Link } from 'react-router';
import styles from '../app.module.css';
import {
  listEvolutionRuns,
  type EvolutionRunSummary,
} from './evolution.client';
import { runStatusLabel, sourceLabel } from './evolution.rules';

function timestamp(value: string) {
  return new Intl.DateTimeFormat('zh-CN', {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(new Date(value));
}

type Props = {
  projectID: string;
  accountID?: string;
  sessionPending: boolean;
  sessionError: Error | null;
};

export function EvolutionSection({
  projectID,
  accountID,
  sessionPending,
  sessionError,
}: Props) {
  const runsQuery = useQuery({
    queryKey: ['evolution-runs', accountID, projectID],
    queryFn: () => listEvolutionRuns(projectID),
    enabled: Boolean(accountID),
  });

  const runs = runsQuery.data ?? [];

  const columns: TableProps<EvolutionRunSummary>['columns'] = [
    {
      title: '任务',
      dataIndex: 'title',
      key: 'title',
      render: (title: string, row) => (
        <Link to={`/projects/${projectID}/evolution?run=${row.id}`}>
          {title}
        </Link>
      ),
    },
    {
      title: '来源',
      dataIndex: 'source',
      key: 'source',
      render: (source: string) => (
        <Tag color={source === 'mcp' ? 'geekblue' : 'default'}>
          {sourceLabel(source)}
        </Tag>
      ),
    },
    {
      title: '状态',
      dataIndex: 'status',
      key: 'status',
      render: (status: string) => (
        <Tag
          color={
            status === 'ready'
              ? 'success'
              : status === 'failed'
                ? 'error'
                : 'processing'
          }
        >
          {runStatusLabel(status)}
        </Tag>
      ),
    },
    {
      title: '规模',
      key: 'scale',
      render: (_, row) => `${row.stage_count} 阶段 · ${row.commit_count} 提交`,
    },
    {
      title: '仓库',
      dataIndex: 'repo_url',
      key: 'repo_url',
      render: (repoURL: string) => (
        <Typography.Text code>{repoURL}</Typography.Text>
      ),
    },
    {
      title: '更新时间',
      dataIndex: 'updated_at',
      key: 'updated_at',
      render: timestamp,
    },
  ];

  if (sessionPending) {
    return (
      <Card
        title="功能演化"
        data-testid="evolution-section"
        loading
        className={styles.section}
      />
    );
  }
  if (sessionError || !accountID) {
    return (
      <Card
        title="功能演化"
        data-testid="evolution-section"
        className={styles.section}
      >
        <Alert
          role="alert"
          type="error"
          title={sessionError?.message ?? '登录状态已失效，请重新登录'}
        />
      </Card>
    );
  }

  return (
    <Card
      title="功能演化"
      data-testid="evolution-section"
      loading={runsQuery.isPending}
      className={styles.section}
      extra={
        <Space size="small">
          <Button size="small" onClick={() => void runsQuery.refetch()}>
            刷新
          </Button>
          <Link to={`/projects/${projectID}/evolution`}>进入演化视图</Link>
        </Space>
      }
    >
      {runsQuery.error ? (
        <Alert
          role="alert"
          type="error"
          title={runsQuery.error.message}
          action={
            <Button onClick={() => void runsQuery.refetch()}>重新加载</Button>
          }
        />
      ) : runs.length > 0 ? (
        <Table<EvolutionRunSummary>
          size="small"
          columns={columns}
          dataSource={runs}
          rowKey="id"
          pagination={false}
          scroll={{ x: true }}
        />
      ) : (
        <Empty description="暂无演化记录">
          <Link to={`/projects/${projectID}/evolution`}>
            新建任务或查看 MCP 指引
          </Link>
        </Empty>
      )}
    </Card>
  );
}
