import { useEffect, useRef, useState } from 'react';
import { useQuery, useInfiniteQuery } from '@tanstack/react-query';
import { Link, useLocation } from 'react-router';
import { Button, Form, Input, Modal, Select, Typography } from 'antd';
import { ArrowDownToLine, Check, FlaskConical, X } from 'lucide-react';
import type { Detail, Schema } from './api';
import { useChange, useWorkspace } from './hooks';
import { date } from './labels';
import { Hint, Loading } from './Shared';
import s from './evaluations.module.css';
import f from './forms.module.css';

function CaseForm({ detail, close }: { detail: Detail; close: () => void }) {
  const { api, project, session } = useWorkspace();
  const { task } = detail;
  const form = useChange(close);
  const files = useQuery({
    queryKey: ['work', session.user.id, project.id, 'resources', task.id],
    queryFn: () => api.resources(task.id),
  });
  const pages = useInfiniteQuery({
    queryKey: ['work', session.user.id, project.id, 'feedback', task.id],
    initialPageParam: undefined as number | undefined,
    queryFn: ({ pageParam }) =>
      api.activity(task.id, { before: pageParam, limit: 100 }),
    getNextPageParam: (page) => page.next_before,
  });
  const corrections =
    pages.data?.pages.flatMap((p) =>
      p.events.filter((e) => ['comment', 'request_answered'].includes(e.kind)),
    ) ?? [];
  const source =
    files.data?.resources.filter(
      (r) =>
        r.kind === 'file' &&
        r.source_task_id === task.id &&
        r.state === 'attached',
    ) ?? [];
  const [correction, setCorrection] = useState<number>();
  const picked = corrections.find((item) => item.id === correction);
  return (
    <Modal open title="创建对照评测" width={560} footer={null} onCancel={close}>
      <Form<Schema['CreateWorkEvaluationRequest']>
        name="evaluation"
        layout="vertical"
        className={f.form}
        requiredMark={false}
        onFinish={(body) => form.mutate(() => api.evaluate(task.id, body))}
      >
        <p className={f.note}>
          原始组与纠正组会使用同一份单页文件。只有纠正组会额外收到选中的记录。两个输出分别存档，原站点保持在线。
        </p>
        <Form.Item
          name="resource_id"
          label="起始文件"
          rules={[{ required: true, message: '选择任务已登记的站点文件' }]}
        >
          <Select
            options={source.map((r) => ({
              label: r.label + ' / ' + r.reference.slice(0, 8),
              value: r.id,
            }))}
            placeholder="选择任务资源中的站点版本文件"
            loading={files.isPending}
          />
        </Form.Item>
        {!files.isPending && !source.length && (
          <p className={f.note}>
            先在资源页签中登记本任务验收过的单页站点文件。
          </p>
        )}
        <Form.Item
          name="correction_event_id"
          label="补充要求的来源"
          rules={[{ required: true, message: '选择一条答复或活动记录' }]}
        >
          <Select
            loading={pages.isPending}
            onChange={setCorrection}
            options={corrections.map((e) => ({
              label: e.summary,
              value: e.id,
            }))}
            placeholder="选择一条已记录的答复或纠正"
          />
        </Form.Item>
        {picked?.detail && <p className={f.note}>{picked.detail}</p>}
        {!pages.isPending && !pages.hasNextPage && !corrections.length && (
          <p className={f.note}>
            在来源任务的活动中记录一条纠正，或选择已经答复的请求。
          </p>
        )}
        {pages.hasNextPage && (
          <Button type="link" onClick={() => void pages.fetchNextPage()}>
            查看更早的记录
          </Button>
        )}
        <Form.Item
          name="instruction"
          label="两组共同的原始要求"
          rules={[{ required: true, whitespace: true }]}
        >
          <Input.TextArea rows={3} maxLength={8000} />
        </Form.Item>
        <Form.Item
          name="expected_text"
          label="交付文件必须包含的文本"
          rules={[{ required: true, whitespace: true }]}
        >
          <Input maxLength={500} />
        </Form.Item>
        <Hint error={form.error ?? pages.error ?? files.error} />
        <div className={f.footer}>
          <Button onClick={close}>取消</Button>
          <Button htmlType="submit" type="primary" loading={form.isPending}>
            创建两项评测任务
          </Button>
        </div>
      </Form>
    </Modal>
  );
}

const labels: Record<string, string> = {
  queued: '待执行',
  running: '执行中',
  waiting: '等待答复',
  failed: '执行失败',
  cancelled: '已取消',
  interrupted: '执行中断',
};
function CaseResult({ item }: { item: Schema['WorkEvaluation'] }) {
  const { session, api, isOwner } = useWorkspace();
  const repeat = useChange();
  const { hash } = useLocation();
  const target = item.trials.some((t) => hash === `#evaluation-${t.task_id}`);
  const section = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (target) section.current?.scrollIntoView({ block: 'center' });
  }, [target]);
  const running = item.trials.some((t) => t.state === 'running');
  const pending = item.trials.some(
    (t) => t.passed === undefined && t.state === 'queued',
  );
  const command = `cloudlet agent evaluate ${item.id} --project ${item.project_id} --endpoint ${location.origin} --email '${session.user.email.replaceAll("'", "'\\''")}'`;
  return (
    <div className={s.result} ref={section} data-target={target}>
      <div className={s.basis}>
        <a
          href={`/api/v1/projects/${item.project_id}/sites/${encodeURIComponent(item.site_name)}/versions/${item.version_id}/artifact`}
          download
        >
          起始文件 {item.site_name}.zip
        </a>
        <time>{date(item.created_at)}</time>
      </div>
      <p>
        检查是否包含 <code>{item.expected_text}</code>
      </p>
      <div className={s.pair}>
        {item.trials.map((t) => (
          <div className={s.variant} key={t.task_id} data-result={t.passed}>
            <span>{t.variant === 'baseline' ? '原始要求' : '加入纠正'}</span>
            <strong>
              {t.passed === undefined ? (
                (labels[t.state] ?? t.state)
              ) : t.passed ? (
                <>
                  <Check size={17} />
                  通过
                </>
              ) : (
                <>
                  <X size={17} />
                  未通过
                </>
              )}
            </strong>
            <Link
              to={`/projects/${item.project_id}/tasks/${t.task_id}?trial=true`}
            >
              查看执行轨迹
            </Link>
            {t.output_version_id && t.output_site && (
              <a
                href={`/api/v1/projects/${item.project_id}/sites/${encodeURIComponent(t.output_site)}/versions/${t.output_version_id}/artifact`}
                download
              >
                <ArrowDownToLine size={14} />
                下载输出
              </a>
            )}
          </div>
        ))}
      </div>
      <details>
        <summary>查看共同输入与纠正记录</summary>
        <p>{item.instruction}</p>
        <p>活动 #{item.correction_event_id}</p>
        <blockquote>{item.correction}</blockquote>
        <p>起始页面 SHA-256</p>
        <code>{item.initial_digest}</code>
        {item.trials.map(
          (t) =>
            t.output_digest && (
              <div key={t.task_id}>
                <p>
                  {t.variant === 'baseline' ? '原始组' : '纠正组'}输出 SHA-256
                </p>
                <code>{t.output_digest}</code>
              </div>
            ),
        )}
      </details>
      {pending && !running && item.created_by === session.user.id && (
        <div className={s.run}>
          <p>在已登录 Codex 的本机运行。两组使用独立的临时目录。</p>
          <Typography.Paragraph copyable={{ text: command }}>
            <code>{command}</code>
          </Typography.Paragraph>
        </div>
      )}
      {!pending && !running && isOwner && (
        <Button
          type="text"
          loading={repeat.isPending}
          onClick={() =>
            repeat.mutate(() =>
              api.evaluate(item.task_id, {
                resource_id: item.resource_id,
                correction_event_id: item.correction_event_id,
                instruction: item.instruction,
                expected_text: item.expected_text,
              }),
            )
          }
        >
          按相同条件重跑
        </Button>
      )}
      <Hint error={repeat.error} />
    </div>
  );
}

export default function Evaluations({ detail }: { detail: Detail }) {
  const { project, session, api, isOwner } = useWorkspace();
  const [create, setCreate] = useState(false);
  const list = useQuery({
    queryKey: [
      'work',
      session.user.id,
      project.id,
      'evaluations',
      detail.task.id,
    ],
    queryFn: () => api.evaluations(detail.task.id),
    refetchInterval: 5000,
  });
  if (
    detail.evaluation_source_id ||
    (!detail.runs.some((r) => r.started_at) && !list.data?.evaluations.length)
  )
    return null;
  return (
    <section className={s.section}>
      <header>
        <h3>
          <FlaskConical size={17} />
          对照评测
        </h3>
        {isOwner && (
          <Button size="small" onClick={() => setCreate(true)}>
            新建评测
          </Button>
        )}
      </header>
      <Hint error={list.error} />
      {list.isPending ? (
        <Loading />
      ) : list.data?.evaluations.length ? (
        list.data.evaluations.map((item) => (
          <CaseResult key={item.id} item={item} />
        ))
      ) : (
        <p>选择已登记的页面和一条历史纠正，核对两组执行的实际输出。</p>
      )}
      {create && <CaseForm detail={detail} close={() => setCreate(false)} />}
    </section>
  );
}
