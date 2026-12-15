import { useMutation } from '@tanstack/react-query';
import { Button, Form, Input, Modal } from 'antd';
import { Check, Copy, GitBranch } from 'lucide-react';
import { useWorkspace } from '../work/hooks';
import { Hint } from '../work/Shared';
import forms from '../work/forms.module.css';
import s from './evolution.module.css';
import {
  createEvolutionRun,
  type EvolutionRunSummary,
} from './evolution.client';
import {
  buildAgentPrompt,
  parseVerifyCommand,
  validateEvolutionRepoURL,
  validateEvolutionTitle,
} from './evolution.rules';

type Values = {
  title: string;
  repo_url: string;
  feature_query?: string;
  verify_command?: string;
};
function check(value: string, validate: (raw: string) => string | null) {
  const issue = validate(value ?? '');
  if (issue) throw new Error(issue);
}

export function CreateAnalysis({
  close,
  saved,
}: {
  close: () => void;
  saved: (run: EvolutionRunSummary) => void;
}) {
  const { project } = useWorkspace();
  const create = useMutation({
    mutationFn: (values: Values) =>
      createEvolutionRun(project.id, {
        title: values.title.trim(),
        repo_url: values.repo_url.trim(),
        feature_query: values.feature_query?.trim() || undefined,
        default_verify_command: parseVerifyCommand(values.verify_command ?? ''),
        source: 'web',
      }),
    onSuccess: saved,
  });
  return (
    <Modal
      open
      title="新建功能分析"
      onCancel={close}
      footer={null}
      width={532}
      closable={!create.isPending}
      keyboard={!create.isPending}
      mask={{ closable: !create.isPending }}
    >
      <Form<Values>
        name="evolution"
        className={forms.form}
        onFinish={(v) => create.mutate(v)}
        layout="vertical"
        requiredMark={false}
        disabled={create.isPending}
      >
        <p className={forms.note}>
          Cloudlet 会保存仓库镜像。创建后，将分析指引交给已连接 MCP 的 Agent。
        </p>
        <Form.Item
          name="title"
          label="分析名称"
          rules={[
            {
              validator: async (_, value) =>
                check(value, validateEvolutionTitle),
            },
          ]}
        >
          <Input placeholder="例如，网关路由的演化" autoFocus />
        </Form.Item>
        <Form.Item
          name="repo_url"
          label="Git 仓库地址"
          rules={[
            {
              validator: async (_, value) =>
                check(value, validateEvolutionRepoURL),
            },
          ]}
        >
          <Input
            prefix={<GitBranch size={15} />}
            autoComplete="off"
            placeholder="https://github.com/wendaining/cloudlet.git"
          />
        </Form.Item>
        <Form.Item
          name="feature_query"
          label="关注的功能（可选）"
          rules={[{ max: 200, message: '功能说明最多 200 个字符' }]}
        >
          <Input.TextArea
            rows={2}
            placeholder="例如，路由何时开始支持路径前缀，如何处理冲突？"
          />
        </Form.Item>
        <Form.Item
          name="verify_command"
          label="默认验证命令（可选）"
          extra="按 JSON 数组填写程序和参数。创建时不会执行命令。"
          rules={[
            {
              validator: async (_, value) => {
                try {
                  parseVerifyCommand(value ?? '');
                } catch (error) {
                  if (error instanceof SyntaxError)
                    throw new Error(
                      '请使用 JSON 数组，例如 ["node", "--test"]',
                      { cause: error },
                    );
                  throw error;
                }
              },
            },
          ]}
        >
          <Input placeholder='["node", "--test"]' autoComplete="off" />
        </Form.Item>
        <Hint error={create.error} />
        <footer className={forms.footer}>
          <Button onClick={close}>取消</Button>
          <Button htmlType="submit" type="primary" loading={create.isPending}>
            {create.isPending ? '正在克隆仓库' : '创建分析'}
          </Button>
        </footer>
      </Form>
    </Modal>
  );
}

export function Guide({
  run,
  close,
}: {
  run?: EvolutionRunSummary;
  close: () => void;
}) {
  const { project, canWrite } = useWorkspace();
  const text = buildAgentPrompt({
    projectID: project.id,
    runID: run?.id,
    repoURL: run?.repo_url,
    featureQuery: run?.feature_query,
    title: run?.title,
    command: run?.default_verify_command,
    readOnly: !canWrite,
  });
  const copy = useMutation({
    mutationFn: async () => {
      if (!navigator.clipboard)
        throw new Error('浏览器无法访问剪贴板。请选中上方内容手动复制。');
      await navigator.clipboard.writeText(text);
    },
  });
  return (
    <Modal open width={620} title="MCP 指引" onCancel={close} footer={null}>
      <p className={forms.note}>
        {canWrite
          ? '将以下内容复制给已连接 Cloudlet 的 Agent。分析结果会自动显示在本页。'
          : '你可以让已连接 Cloudlet 的 Agent 阅读现有记录。'}
      </p>
      <pre className={s.prompt}>{text}</pre>
      <Hint error={copy.error} />
      <footer className={forms.footer}>
        <Button onClick={close}>关闭</Button>
        <Button
          type="primary"
          loading={copy.isPending}
          icon={copy.isSuccess ? <Check size={16} /> : <Copy size={16} />}
          onClick={() => copy.mutate()}
        >
          {copy.isSuccess ? '已复制' : '复制指引'}
        </Button>
      </footer>
    </Modal>
  );
}
