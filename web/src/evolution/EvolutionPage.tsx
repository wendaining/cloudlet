import { useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Empty,
  Form,
  Input,
  Modal,
  Result,
  Space,
  Tag,
  Typography,
} from 'antd';
import { Link, useParams } from 'react-router';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { project, projectMembers, session } from '../client';
import {
  cleanupEvolutionCheckouts,
  createEvolutionRun,
  getEvolutionRun,
  listEvolutionRuns,
  type EvolutionRunSummary,
} from './evolution.client';
import {
  parseVerifyCommand,
  runStatusLabel,
  sourceLabel,
  validateEvolutionRepoURL,
  validateEvolutionTitle,
} from './evolution.rules';
import { DualTrackGraph } from './DualTrackGraph';
import { EvolutionGuide } from './EvolutionGuide';
import styles from './evolution.module.css';

type CreateFormValues = {
  title: string;
  repo_url: string;
  feature_query?: string;
  verify_command?: string;
};

export function EvolutionPage() {
  const { projectID } = useParams<{ projectID: string }>();
  const cache = useQueryClient();
  const [form] = Form.useForm<CreateFormValues>();
  const [selectedRunID, setSelectedRunID] = useState<string | null>(null);
  const [createOpen, setCreateOpen] = useState(false);

  const account = useQuery({ queryKey: ['session'], queryFn: session });
  const accountID = account.data?.user.id;

  const projectQuery = useQuery({
    queryKey: ['project', projectID],
    queryFn: () => {
      if (!projectID) throw new Error('项目标识缺失');
      return project(projectID);
    },
    enabled: Boolean(projectID),
  });

  const membersQuery = useQuery({
    queryKey: ['project-members', accountID, projectID],
    queryFn: () => {
      if (!projectID) throw new Error('项目标识缺失');
      return projectMembers(projectID);
    },
    enabled: Boolean(accountID && projectID),
  });

  const runsQuery = useQuery({
    queryKey: ['evolution-runs', accountID, projectID],
    queryFn: () => {
      if (!projectID) throw new Error('项目标识缺失');
      return listEvolutionRuns(projectID);
    },
    enabled: Boolean(accountID && projectID && projectQuery.data),
  });

  const effectiveRunID = selectedRunID ?? runsQuery.data?.[0]?.id ?? null;

  const detailQuery = useQuery({
    queryKey: ['evolution-run-detail', accountID, projectID, effectiveRunID],
    queryFn: () => {
      if (!projectID || !effectiveRunID) throw new Error('演化任务标识缺失');
      return getEvolutionRun(projectID, effectiveRunID);
    },
    enabled: Boolean(accountID && projectID && effectiveRunID),
  });

  const createMutation = useMutation({
    mutationFn: async (values: CreateFormValues) => {
      if (!projectID) throw new Error('项目标识缺失');
      return createEvolutionRun(projectID, {
        title: values.title.trim(),
        repo_url: values.repo_url.trim(),
        feature_query: values.feature_query?.trim() || undefined,
        default_verify_command: parseVerifyCommand(values.verify_command ?? ''),
        source: 'web',
      });
    },
    onSuccess: async (created: EvolutionRunSummary) => {
      setSelectedRunID(created.id);
      setCreateOpen(false);
      form.resetFields();
      await cache.invalidateQueries({
        queryKey: ['evolution-runs', accountID, projectID],
      });
    },
  });

  const cleanupMutation = useMutation({
    mutationFn: async (runID: string) => {
      if (!projectID) throw new Error('项目标识缺失');
      return cleanupEvolutionCheckouts(projectID, runID);
    },
    onSuccess: async () => {
      await Promise.all([
        cache.invalidateQueries({
          queryKey: ['evolution-runs', accountID, projectID],
        }),
        cache.invalidateQueries({
          queryKey: [
            'evolution-run-detail',
            accountID,
            projectID,
            effectiveRunID,
          ],
        }),
      ]);
    },
  });

  if (!projectID) return <Result status="404" title="页面不存在" />;
  if (projectQuery.isPending) {
    return (
      <main className={styles.page}>
        <Card loading />
      </main>
    );
  }
  if (!projectQuery.data) {
    return (
      <main className={styles.page}>
        <Result
          status="404"
          title="项目不存在或没有访问权限"
          extra={<Link to="/projects">返回项目列表</Link>}
        />
      </main>
    );
  }

  const myRole = membersQuery.data?.find((m) => m.user_id === accountID)?.role;
  const canWrite = myRole === 'owner' || myRole === 'developer';

  return (
    <main className={styles.page}>
      <div className={styles.headerRow}>
        <div>
          <Typography.Title level={3} style={{ margin: 0 }}>
            功能演化拆解 · {projectQuery.data.name}
          </Typography.Title>
          <Typography.Text type="secondary">
            基于 Git
            历史定位最小引入版本，呈现「抽象阶段工作线」与「提交实际变更线」
          </Typography.Text>
        </div>
        <Space>
          <Link to={`/projects/${projectID}`}>返回项目详情</Link>
          <Button onClick={() => void runsQuery.refetch()}>刷新</Button>
          {canWrite ? (
            <Button type="primary" onClick={() => setCreateOpen(true)}>
              新建演化任务
            </Button>
          ) : null}
        </Space>
      </div>

      {runsQuery.error ? (
        <Alert
          type="error"
          title={runsQuery.error.message}
          className={styles.section}
        />
      ) : null}

      <Card
        title="演化任务记录（含前端创建与 MCP 直连写入）"
        className={styles.section}
      >
        {runsQuery.data && runsQuery.data.length > 0 ? (
          <div className={styles.runsGrid}>
            {runsQuery.data.map((run) => {
              const selected = run.id === effectiveRunID;
              return (
                <div
                  key={run.id}
                  role="button"
                  tabIndex={0}
                  data-testid={`evolution-run-${run.id}`}
                  className={`${styles.runCard} ${selected ? styles.runCardSelected : ''}`}
                  onClick={() => setSelectedRunID(run.id)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      setSelectedRunID(run.id);
                    }
                  }}
                >
                  <div className={styles.cardTitle}>{run.title}</div>
                  <Space size={4} wrap style={{ marginBottom: 6 }}>
                    <Tag color={run.source === 'mcp' ? 'geekblue' : 'default'}>
                      {sourceLabel(run.source)}
                    </Tag>
                    <Tag
                      color={run.status === 'ready' ? 'success' : 'processing'}
                    >
                      {runStatusLabel(run.status)}
                    </Tag>
                    <Tag>
                      {run.stage_count} 阶段 / {run.commit_count} 提交
                    </Tag>
                  </Space>
                  <div className={styles.cardMeta}>
                    {run.feature_query
                      ? `主题：${run.feature_query}`
                      : run.repo_url}
                  </div>
                </div>
              );
            })}
          </div>
        ) : (
          <Empty description="暂无演化记录，可点击右上角“新建演化任务”或直接使用本地 Agent 通过 /mcp 创建。" />
        )}
      </Card>

      {detailQuery.data ? (
        <>
          <Card
            title={`任务概览：${detailQuery.data.run.title}`}
            className={styles.section}
            extra={
              canWrite ? (
                <Button
                  loading={cleanupMutation.isPending}
                  onClick={() =>
                    cleanupMutation.mutate(detailQuery.data.run.id)
                  }
                >
                  清理临时检出 ({detailQuery.data.run.active_checkout_count})
                </Button>
              ) : null
            }
          >
            <Space direction="vertical" size={4} style={{ width: '100%' }}>
              <div>
                仓库地址：
                <Typography.Text code>
                  {detailQuery.data.run.repo_url}
                </Typography.Text>
              </div>
              {detailQuery.data.run.summary ? (
                <div>总结：{detailQuery.data.run.summary}</div>
              ) : null}
              {cleanupMutation.isSuccess ? (
                <Alert
                  type="success"
                  role="status"
                  title={`已清理 ${cleanupMutation.data.cleaned_count} 个临时检出工作区`}
                />
              ) : null}
              {cleanupMutation.error ? (
                <Alert
                  type="error"
                  role="alert"
                  title={cleanupMutation.error.message}
                />
              ) : null}
            </Space>
          </Card>

          <DualTrackGraph detail={detailQuery.data} />

          <EvolutionGuide
            projectID={projectID}
            runID={detailQuery.data.run.id}
            repoURL={detailQuery.data.run.repo_url}
            featureQuery={detailQuery.data.run.feature_query}
          />
        </>
      ) : (
        <EvolutionGuide projectID={projectID} />
      )}

      <Modal
        title="新建功能演化任务"
        open={createOpen}
        onCancel={() => {
          createMutation.reset();
          setCreateOpen(false);
        }}
        onOk={() => form.submit()}
        okText="创建并克隆镜像"
        cancelText="取消"
        confirmLoading={createMutation.isPending}
      >
        <Form<CreateFormValues>
          form={form}
          layout="vertical"
          onFinish={(values) => createMutation.mutate(values)}
        >
          <Form.Item
            name="title"
            label="任务标题"
            rules={[
              {
                validator: (_, val: string) => {
                  const msg = validateEvolutionTitle(val ?? '');
                  return msg
                    ? Promise.reject(new Error(msg))
                    : Promise.resolve();
                },
              },
            ]}
          >
            <Input placeholder="例如：Gateway 路径前缀路由演化" />
          </Form.Item>
          <Form.Item
            name="repo_url"
            label="Git 仓库地址"
            rules={[
              {
                validator: (_, val: string) => {
                  const msg = validateEvolutionRepoURL(val ?? '');
                  return msg
                    ? Promise.reject(new Error(msg))
                    : Promise.resolve();
                },
              },
            ]}
          >
            <Input placeholder="https://github.com/wendaining/cloudlet.git" />
          </Form.Item>
          <Form.Item name="feature_query" label="目标功能主题（可选）">
            <Input placeholder="例如：path_prefix routing" />
          </Form.Item>
          <Form.Item name="verify_command" label="默认隔离验证命令（可选）">
            <Input placeholder="例如：go test ./internal/gateway" />
          </Form.Item>
          {createMutation.error ? (
            <Alert
              type="error"
              role="alert"
              title={createMutation.error.message}
            />
          ) : null}
        </Form>
      </Modal>
    </main>
  );
}
