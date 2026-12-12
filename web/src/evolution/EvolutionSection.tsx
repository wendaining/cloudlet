import { useQuery } from '@tanstack/react-query';
import { Alert, Button, Card, Space, Table, Tag, Typography } from 'antd';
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

  const runs = [...(runsQuery.data ?? [])].sort(
    (a, b) => Date.parse(b.updated_at) - Date.parse(a.updated_at),
  );
  const latestRun = runs[0];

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
      onCell: () => ({ style: { whiteSpace: 'nowrap' } }),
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
      onCell: () => ({ style: { whiteSpace: 'nowrap' } }),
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
      onCell: () => ({ style: { whiteSpace: 'nowrap' } }),
      render: (_, row) => `${row.stage_count} 阶段 · ${row.commit_count} 提交`,
    },
    {
      title: '仓库',
      dataIndex: 'repo_url',
      key: 'repo_url',
      render: (repoURL: string) => (
        <Typography.Text
          code
          ellipsis={{ tooltip: repoURL }}
          style={{
            maxWidth: 260,
            display: 'inline-block',
            verticalAlign: 'bottom',
          }}
        >
          {repoURL}
        </Typography.Text>
      ),
    },
    {
      title: '更新时间',
      dataIndex: 'updated_at',
      key: 'updated_at',
      onCell: () => ({ style: { whiteSpace: 'nowrap' } }),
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
      ) : (
        <Table<EvolutionRunSummary>
          size="small"
          columns={columns}
          dataSource={latestRun ? [latestRun] : []}
          rowKey="id"
          pagination={false}
          scroll={{ x: true }}
          locale={{
            emptyText: (
              <Typography.Text type="secondary">暂无演化记录</Typography.Text>
            ),
          }}
          summary={
            latestRun
              ? () => (
                  <Table.Summary.Row>
                    <Table.Summary.Cell
                      index={0}
                      colSpan={columns.length}
                      align="center"
                    >
                      <Link
                        to={`/projects/${projectID}/evolution`}
                        style={{
                          display: 'block',
                          padding: '4px 12px',
                          background: 'rgba(0, 0, 0, 0.02)',
                          borderRadius: 4,
                        }}
                      >
                        <Typography.Text type="secondary">
                          {runs.length > 1
                            ? `查看全部 ${runs.length} 条演化记录 →`
                            : '查看全部演化记录 →'}
                        </Typography.Text>
                      </Link>
                    </Table.Summary.Cell>
                  </Table.Summary.Row>
                )
              : undefined
          }
        />
      )}
    </Card>
  );
}
