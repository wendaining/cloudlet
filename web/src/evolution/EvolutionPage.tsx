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
  Select,
  Space,
  Tag,
  Typography,
} from 'antd';
import { Link, useParams, useSearchParams } from 'react-router';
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
  buildAgentPrompt,
  parseVerifyCommand,
  runStatusLabel,
  sourceLabel,
  validateEvolutionRepoURL,
  validateEvolutionTitle,
} from './evolution.rules';
import { DualTrackGraph } from './DualTrackGraph';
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
  const [searchParams, setSearchParams] = useSearchParams();
  const [selectedRunID, setSelectedRunID] = useState<string | null>(null);
  const queryRunID = searchParams.get('run');
  const [createOpen, setCreateOpen] = useState(false);
  const [guideOpen, setGuideOpen] = useState(false);
  const [copied, setCopied] = useState(false);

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

  const runs = runsQuery.data ?? [];
  const validQueryRunID =
    queryRunID && (runs.length === 0 || runs.some((r) => r.id === queryRunID))
      ? queryRunID
      : null;
  const effectiveRunID =
    selectedRunID ?? validQueryRunID ?? runs[0]?.id ?? null;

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
      setSearchParams({ run: created.id }, { replace: true });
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
  const currentRun = detailQuery.data?.run;
  const promptText = buildAgentPrompt({
    projectID,
    runID: currentRun?.id,
    repoURL: currentRun?.repo_url,
    featureQuery: currentRun?.feature_query,
  });

  const copyPrompt = async () => {
    try {
      await navigator.clipboard.writeText(promptText);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  };

  return (
    <main className={styles.page}>
      <div className={styles.toolbar}>
        <div className={styles.toolbarLeft}>
          <Typography.Title level={4} style={{ margin: 0 }}>
            功能演化
          </Typography.Title>
          <Select
            aria-label="选择演化任务"
            data-testid="evolution-run-select"
            style={{ minWidth: 300 }}
            placeholder="选择演化任务"
            value={effectiveRunID ?? undefined}
            onChange={(val) => {
              setSelectedRunID(val);
              setSearchParams({ run: val }, { replace: true });
            }}
            options={runs.map((r) => ({
              value: r.id,
              label: `${r.title} (${sourceLabel(r.source)} · ${r.stage_count}/${r.commit_count})`,
            }))}
          />
        </div>
        <Space wrap size={6}>
          {canWrite ? (
            <Button type="primary" onClick={() => setCreateOpen(true)}>
              新建任务
            </Button>
          ) : null}
          {canWrite && currentRun ? (
            <Button
              loading={cleanupMutation.isPending}
              onClick={() => cleanupMutation.mutate(currentRun.id)}
            >
              清理检出 ({currentRun.active_checkout_count})
            </Button>
          ) : null}
          <Button
            onClick={() => {
              setCopied(false);
              setGuideOpen(true);
            }}
          >
            MCP 指引
          </Button>
          <Button onClick={() => void runsQuery.refetch()}>刷新</Button>
          <Link to={`/projects/${projectID}`}>返回项目</Link>
        </Space>
      </div>

      {runsQuery.error ? (
        <Alert
          type="error"
          title={runsQuery.error.message}
          style={{ marginBottom: 12 }}
        />
      ) : null}

      {cleanupMutation.isSuccess ? (
        <Alert
          type="success"
          role="status"
          style={{ marginBottom: 12 }}
          title={`已清理 ${cleanupMutation.data.cleaned_count} 个临时检出工作区`}
        />
      ) : null}

      {currentRun ? (
        <div className={styles.runMetaBar} data-testid="evolution-run-meta">
          <Tag color={currentRun.source === 'mcp' ? 'geekblue' : 'default'}>
            {sourceLabel(currentRun.source)}
          </Tag>
          <Tag color={currentRun.status === 'ready' ? 'success' : 'processing'}>
            {runStatusLabel(currentRun.status)}
          </Tag>
          <Typography.Text code>{currentRun.repo_url}</Typography.Text>
          {currentRun.summary ? (
            <Typography.Text type="secondary">
              {currentRun.summary}
            </Typography.Text>
          ) : null}
        </div>
      ) : null}

      {detailQuery.data ? (
        <DualTrackGraph detail={detailQuery.data} />
      ) : (
        <Card size="small">
          <Empty description="暂无演化记录，可通过「新建任务」或本地 Agent 直连 /mcp 创建。" />
        </Card>
      )}

      <Modal
        title="Agent / MCP 协同指引"
        open={guideOpen}
        onCancel={() => setGuideOpen(false)}
        footer={[
          <Button key="copy" type="primary" onClick={() => void copyPrompt()}>
            {copied ? '已复制提示词' : '复制提示词'}
          </Button>,
          <Button key="close" onClick={() => setGuideOpen(false)}>
            关闭
          </Button>,
        ]}
      >
        <Space orientation="vertical" style={{ width: '100%' }}>
          <Typography.Paragraph style={{ marginBottom: 4 }}>
            本地 Agent 连接 Cloudlet{' '}
            <Typography.Text code>/mcp</Typography.Text> 后可直接调用{' '}
            <Typography.Text code>create_evolution_run</Typography.Text>{' '}
            写入结果，无需预先在前端建任务。
          </Typography.Paragraph>
          <pre className={styles.promptPre}>{promptText}</pre>
          {copied ? (
            <Alert type="success" title="已复制到剪贴板" role="status" />
          ) : null}
        </Space>
      </Modal>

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
