import { useQuery } from '@tanstack/react-query';
import { AutoComplete, Form } from 'antd';
import { useWorkspace, type Workspace } from './hooks';
import { Hint } from './Shared';
import type { Schema } from './api';
import s from './executors.module.css';

type Executor = Schema['WorkExecutor'];

function useExecutors({ session, project, api }: Workspace) {
  return useQuery({
    queryKey: ['work', session.user.id, project.id, 'executors'],
    queryFn: api.executors,
    refetchInterval: 5000,
  });
}

function Contact({ item }: { item: Executor }) {
  const at = item.last_seen_at;
  return (
    <span className={s.contact}>
      <span data-recent={item.recent}>
        {at ? (item.recent ? '最近联系' : '联系超时') : '尚未联系'}
      </span>
      {at && (
        <time dateTime={at}>
          {new Date(at).toLocaleString('zh-CN', {
            month: 'numeric',
            day: 'numeric',
            hour: '2-digit',
            minute: '2-digit',
            second: '2-digit',
            hour12: false,
          })}
        </time>
      )}
      <span>排队 {item.queued}</span>
      <span>执行中 {item.running}</span>
    </span>
  );
}

export function ExecutorList({
  workspace,
  agent,
  select,
}: {
  workspace: Workspace;
  agent: string;
  select: (agent: string) => void;
}) {
  const query = useExecutors(workspace);
  if (query.error) return <Hint error={query.error} />;
  if (!query.data) return <p className={s.note}>正在查询执行端…</p>;
  const { executors } = query.data;
  return (
    <section className={s.list} aria-label="我的执行端">
      {executors.length ? (
        <>
          <p>选择名称可切换启动命令。超过 45 秒未联系会显示超时。</p>
          <div className={s.rows}>
            {executors.map((item) => (
              <button
                key={item.agent}
                type="button"
                aria-pressed={item.agent === agent}
                onClick={() => select(item.agent)}
              >
                <strong>{item.agent}</strong>
                <Contact item={item} />
              </button>
            ))}
          </div>
        </>
      ) : (
        <p>最近 24 小时没有执行端联系此项目。启动后可在此查看最近联系时间。</p>
      )}
    </section>
  );
}

export function ExecutorField() {
  const workspace = useWorkspace();
  const query = useExecutors(workspace);
  const form = Form.useFormInstance();
  const name = Form.useWatch('agent', form);
  const executors = query.data?.executors;
  const current = executors?.find((item) => item.agent === name);
  return (
    <Form.Item
      label="执行端名称"
      name="agent"
      rules={[
        {
          required: true,
          pattern: /^(?!evaluation-)[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/,
          message:
            '以字母或数字开头，可含点、下划线和连字符。请避开 evaluation- 前缀。',
        },
      ]}
      extra={
        query.error ? (
          <Hint error={query.error} />
        ) : executors ? (
          <div className={s.note}>
            {current && <Contact item={current} />}
            {!current?.recent && (
              <span>
                {current ? '' : '同名执行端最近 24 小时未联系。'}
                可以先分派，再打开「连接执行端」启动。
              </span>
            )}
          </div>
        ) : (
          '正在查询执行端…'
        )
      }
    >
      <AutoComplete
        maxLength={64}
        options={executors?.map((item) => ({
          value: item.agent,
          label: (
            <div className={s.option}>
              <strong>{item.agent}</strong>
              <Contact item={item} />
            </div>
          ),
        }))}
      />
    </Form.Item>
  );
}

export function QueuedExecutor({ agent }: { agent: string }) {
  const workspace = useWorkspace();
  const query = useExecutors(workspace);
  if (query.error) return <Hint error={query.error} />;
  if (!query.data) return null;
  const item = query.data.executors.find((e) => e.agent === agent);
  if (item?.recent) return null;
  return (
    <div className={s.notice}>
      <span>
        {item?.last_seen_at
          ? '执行端联系超时。'
          : '最近 24 小时未收到同名执行端的联系。'}
      </span>
      <button type="button" onClick={() => workspace.connect(agent)}>
        查看连接说明
      </button>
    </div>
  );
}
