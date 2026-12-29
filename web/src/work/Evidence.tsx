import { useState } from 'react';
import { Button, Form, Input, Select } from 'antd';
import {
  ExternalLink,
  Globe,
  History,
  RotateCw,
  ShieldCheck,
  ShieldAlert,
} from 'lucide-react';
import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { projectSites, staticSitePublication } from '../client';
import { type Check, type Task } from './api';
import { checkText, date } from './labels';
import { useChange, useWorkspace } from './hooks';
import { Hint, Loading } from './Shared';
import s from './evidence.module.css';

function CheckedPage({ check }: { check: Check }) {
  return (
    <a
      href={`/api/v1/projects/${check.project_id}/checks/${check.id}/page`}
      target="_blank"
      rel="noreferrer"
    >
      查看验收首页
      <ExternalLink size={14} />
    </a>
  );
}

export function EvidenceBar({
  check,
  open,
}: {
  check: Check;
  open: () => void;
}) {
  const { project, session } = useWorkspace();
  const local = ['localhost', '127.0.0.1', '[::1]'].includes(location.hostname);
  const gateway = local || !check.host.endsWith('.localhost');
  const url = useQuery({
    queryKey: [
      'work',
      session.user.id,
      project.id,
      'published',
      check.site_name,
    ],
    queryFn: () => staticSitePublication(project.id, check.site_name),
    enabled: gateway,
    refetchInterval: 10000,
  });
  const good = check.passed && !check.changes.length;
  const Icon = good ? ShieldCheck : ShieldAlert;
  return (
    <>
      <div className={s.bar} data-ok={good}>
        <button onClick={open}>
          <Icon size={20} />
          <span>
            <strong>{checkText(check)}</strong>
            <small>
              {check.changes.join('、') ||
                `HTTP ${check.status_code}  /  ${check.host}`}
            </small>
          </span>
        </button>
        {gateway && url.data?.version_id === check.version_id && (
          <a href={url.data.url} target="_blank" rel="noreferrer">
            打开预览
            <ExternalLink size={14} />
          </a>
        )}
        {!gateway && check.status_code === 200 && <CheckedPage check={check} />}
      </div>
      <Hint error={url.error} />
    </>
  );
}

function CheckDetail({ check }: { check: Check }) {
  return (
    <details className={s.receipt}>
      <summary>
        <span>{checkText(check)}</span>
        <time>{date(check.checked_at)}</time>
      </summary>
      <dl>
        {check.changes.length > 0 && (
          <>
            <dt>变化条件</dt>
            <dd>{check.changes.join('、')}</dd>
          </>
        )}
        <dt>当次结果</dt>
        <dd>
          {check.passed ? '通过' : '未通过'}，HTTP {check.status_code}
        </dd>
        <dt>站点首页</dt>
        <dd>
          {check.host}
          {check.status_code === 200 && <CheckedPage check={check} />}
        </dd>
        <dt>预期正文</dt>
        <dd>{check.expected_text}</dd>
        <dt>发布版本</dt>
        <dd>
          <code>{check.version_id}</code>
        </dd>
        <dt>发布修订</dt>
        <dd>{new Date(check.revision).toLocaleString('zh-CN')}</dd>
        <dt>运行环境</dt>
        <dd>
          {check.instance}，数据库版本 {check.schema_version}
        </dd>
        <dt>验收程序</dt>
        <dd>{check.verifier}</dd>
        <dt>产物摘要</dt>
        <dd>
          <code>{check.artifact_digest}</code>
        </dd>
        <dt>响应摘要</dt>
        <dd>
          <code>{check.response_digest}</code>
        </dd>
        <dt>要求摘要</dt>
        <dd>
          <code>{check.requirement_digest}</code>
        </dd>
      </dl>
    </details>
  );
}

export function Evidence({
  task,
  check,
  running,
}: {
  task: Task;
  check?: Check;
  running: boolean;
}) {
  const { project, api, session, canWrite } = useWorkspace();
  const [edit, setEdit] = useState(false);
  const editable = canWrite && !running;
  const loadSites = editable && (!check || edit);
  const key = ['work', session.user.id, project.id];
  const sites = useInfiniteQuery({
    queryKey: [...key, 'sites'],
    queryFn: ({ pageParam }) => projectSites(project.id, pageParam),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (page) => page.next_cursor,
    enabled: loadSites,
  });
  const history = useInfiniteQuery({
    queryKey: [...key, 'evidence', task.id],
    queryFn: ({ pageParam }) =>
      api.checks({ task_id: task.id, before: pageParam }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (page) => page.next_before,
    refetchInterval: 12000,
  });
  const verify = useChange(() => setEdit(false));
  const submit = (values: { site_name: string; expected_text: string }) =>
    verify.mutate(() =>
      api.check(task.id, {
        site_name: values.site_name,
        expected_text: values.expected_text,
        expected_version: task.version,
      }),
    );
  return (
    <div className={s.evidence}>
      <h3>
        <Globe size={17} />
        站点验收
      </h3>
      <p>通过 Gateway 访问已发布的站点，检查首页状态和响应正文。</p>
      {running && canWrite && (
        <p>执行期间仅当前执行端可复验。请先取消当前执行，再修改验收条件。</p>
      )}
      {loadSites ? (
        <Form
          name="check"
          layout="vertical"
          requiredMark={false}
          initialValues={check}
          onFinish={submit}
        >
          <Form.Item
            name="site_name"
            label="站点名称"
            rules={[{ required: true }]}
          >
            <Select
              showSearch
              loading={sites.isPending}
              placeholder="选择已发布的站点"
              options={sites.data?.pages.flatMap((p) =>
                p.sites.map((t) => ({ label: t.name, value: t.name })),
              )}
            />
          </Form.Item>
          {sites.hasNextPage && (
            <Button onClick={() => void sites.fetchNextPage()}>更多站点</Button>
          )}
          <Form.Item
            name="expected_text"
            label="首页应包含的正文"
            rules={[{ required: true, whitespace: true }]}
          >
            <Input maxLength={500} placeholder="例如当前版本号" />
          </Form.Item>
          <div className={s.buttons}>
            <Button type="primary" htmlType="submit" loading={verify.isPending}>
              执行验收
            </Button>
            {check && <Button onClick={() => setEdit(false)}>取消</Button>}
          </div>
        </Form>
      ) : check ? (
        <>
          <p>
            预期 {check.host} 的首页包含 <strong>{check.expected_text}</strong>
          </p>
          {editable && (
            <div className={s.buttons}>
              <Button
                type="primary"
                icon={<RotateCw size={15} />}
                onClick={() => submit(check)}
                loading={verify.isPending}
              >
                重新验收
              </Button>
              <Button onClick={() => setEdit(true)}>修改条件</Button>
            </div>
          )}
        </>
      ) : (
        <p>暂无验收条件。</p>
      )}
      <Hint error={verify.error ?? sites.error ?? history.error} />
      <h3>
        <History size={17} />
        验收历史
      </h3>
      {history.isPending ? (
        <Loading />
      ) : (
        history.data?.pages
          .flatMap((p) => p.checks)
          .map((c) => <CheckDetail key={c.id} check={c} />)
      )}
      {history.data?.pages[0].checks.length === 0 && (
        <p>首次验收后将显示版本和响应摘要。</p>
      )}
      {history.hasNextPage && (
        <Button onClick={() => void history.fetchNextPage()}>更多记录</Button>
      )}
    </div>
  );
}
