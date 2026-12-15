import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Button, Checkbox, Form, Input, Modal, Select } from 'antd';
import { Boxes, Plus } from 'lucide-react';
import { Link } from 'react-router';
import { useWorkspace, useChange, useTasks } from './hooks';
import type { Schema, Task } from './api';
import { options, date } from './labels';
import { EmptyState, Loading, Hint } from './Shared';
import f from './forms.module.css';
import s from './pages.module.css';

type Resource = Schema['WorkResource'];
type Action = Schema['WorkResourceAction'];
const kinds: Record<Resource['kind'], string> = {
  container: '应用容器',
  browser: '浏览器会话',
  postgres: 'PostgreSQL 绑定',
  file: '站点版本文件',
};
const actions: Record<Action, string> = {
  borrow: '借用',
  return: '归还',
  transfer: '移交',
  retain: '长期保留',
  release: '解除关联',
  inspect: '核对状态',
};
const states: Record<string, string> = {
  attached: '已登记',
  releasing: '正在回收',
  released: '已释放',
  missing: '已不可用',
  changed: '实际资源已变更',
};
type Change = { resource: Resource; action: Action };
export default function Resources({
  task,
  readOnly,
}: {
  task: Task;
  readOnly?: boolean;
}) {
  const { api, project, session, isOwner } = useWorkspace();
  const result = useQuery({
    queryKey: ['work', session.user.id, project.id, 'resources', task.id],
    queryFn: () => api.resources(task.id),
    refetchInterval: 8000,
  });
  const [change, setChange] = useState<Change | 'new'>();
  const [q, setQ] = useState('');
  const all = useTasks({ q: q || undefined });
  const tasks = all.data?.pages.flatMap((p) => p.tasks) ?? [];
  const save = useChange(() => setChange(undefined));
  const kind = change === 'new' ? undefined : change?.resource.kind;
  const [form] = Form.useForm<Schema['AttachWorkResourceRequest']>();
  const selected = Form.useWatch('kind', form);
  const terminal = ['done', 'closed'].includes(task.status);
  function link(id: string) {
    const row = tasks.find((t) => t.id === id);
    return (
      <Link to={`/projects/${project.id}/tasks/${id}`} className={s.reference}>
        {row ? `#${row.number} ${row.title}` : id}
      </Link>
    );
  }
  const open = (c: Change | 'new') => {
    save.reset();
    setQ('');
    setChange(c);
  };
  if (result.isPending) return <Loading />;
  if (result.error) return <Hint error={result.error} />;
  return (
    <section>
      <div className={s.heading}>
        <h3>
          <Boxes size={17} />
          任务资源
        </h3>
        {isOwner && !readOnly && (
          <Button icon={<Plus size={15} />} onClick={() => open('new')}>
            登记资源
          </Button>
        )}
      </div>
      {result.data.resources.length === 0 && (
        <EmptyState
          title="没有关联的资源"
          body="项目所有者可以登记已有执行和数据，追踪借用、移交与回收。"
        />
      )}
      {result.data.resources.map((r) => (
        <article className={s.review} key={r.id}>
          <div className={s.reviewLine}>
            <strong>
              {kinds[r.kind]} / {r.label}
            </strong>
            <span>
              {states[r.state]} · {r.temporary ? '临时' : '保留'}
            </span>
          </div>
          <p>{r.reason}</p>
          <p>
            来源 {link(r.source_task_id)}{' '}
            {r.owner_task_id !== r.source_task_id && (
              <>当前归属 {link(r.owner_task_id)}</>
            )}
          </p>
          {r.loans.map((l) => (
            <p key={l.task_id}>
              借用 {link(l.task_id)} {l.reason}
            </p>
          ))}
          <p>
            最近核对 {date(r.updated_at)} / {r.observed}
          </p>
          <p>
            <code>{r.reference}</code>
          </p>
          {isOwner && !readOnly && r.state === 'attached' && (
            <div className={s.actions}>
              {options(actions)
                .filter(({ value }) =>
                  value === 'return'
                    ? r.loans.length > 0
                    : value === 'retain'
                      ? r.temporary
                      : value === 'release'
                        ? !r.temporary && r.loans.length === 0
                        : true,
                )
                .map(({ label, value }) => (
                  <Button
                    size="small"
                    key={value}
                    onClick={() => open({ resource: r, action: value })}
                  >
                    {label}
                  </Button>
                ))}
            </div>
          )}
        </article>
      ))}
      {change === 'new' && (
        <Modal
          open
          title="登记资源"
          footer={null}
          onCancel={() => setChange(undefined)}
        >
          <Form
            form={form}
            initialValues={{ kind: 'file' }}
            name="attach"
            layout="vertical"
            requiredMark={false}
            preserve={false}
            onFinish={(v) => save.mutate(() => api.attach(task.id, v))}
          >
            <Form.Item name="kind" label="资源类型">
              <Select disabled={terminal} options={options(kinds)} />
            </Form.Item>
            {terminal && (
              <p className={f.note}>
                已结束的任务只能保留本任务验收记录中的站点版本。
              </p>
            )}
            <Form.Item
              name="reference"
              label={
                selected === 'postgres'
                  ? '绑定名称'
                  : selected === 'file'
                    ? '站点版本 ID'
                    : '资源 ID'
              }
              rules={[{ required: true, whitespace: true }]}
            >
              <Input maxLength={200} />
            </Form.Item>
            <Form.Item
              name="reason"
              label="用途"
              rules={[{ required: true, whitespace: true }]}
            >
              <Input maxLength={500} />
            </Form.Item>
            {(selected === 'container' || selected === 'browser') && (
              <Form.Item name="temporary" valuePropName="checked">
                <Checkbox>
                  任务结束或执行失联且没有借用时，自动停止本次执行
                </Checkbox>
              </Form.Item>
            )}
            <Hint error={save.error} />
            <Button htmlType="submit" type="primary" loading={save.isPending}>
              确认登记
            </Button>
          </Form>
        </Modal>
      )}
      {change && change !== 'new' && (
        <Modal
          open
          title={actions[change.action] + kinds[kind!]}
          footer={null}
          onCancel={() => setChange(undefined)}
        >
          <Form<{ task_id?: string; reason: string }>
            name="resource"
            className={f.form}
            layout="vertical"
            requiredMark={false}
            onFinish={(v) =>
              save.mutate(() =>
                api.manage(change.resource.id, {
                  ...v,
                  action: change.action,
                  expected_version: change.resource.version,
                }),
              )
            }
          >
            <p className={f.note}>{change.resource.label}</p>
            {['borrow', 'return', 'transfer'].includes(change.action) && (
              <Form.Item
                name="task_id"
                label="相关任务"
                rules={[{ required: true }]}
              >
                <Select
                  showSearch={{ filterOption: false, onSearch: setQ }}
                  options={
                    change.action === 'return'
                      ? change.resource.loans.map((l) => ({
                          value: l.task_id,
                          label:
                            tasks.find((t) => t.id === l.task_id)?.title ??
                            l.task_id,
                        }))
                      : tasks
                          .filter(
                            (t) =>
                              t.id !== change.resource.owner_task_id &&
                              !['done', 'closed'].includes(t.status),
                          )
                          .map((t) => ({
                            label: `#${t.number} ${t.title}`,
                            value: t.id,
                          }))
                  }
                />
              </Form.Item>
            )}
            <Form.Item
              name="reason"
              label="操作原因"
              rules={[{ required: true, whitespace: true }]}
            >
              <Input maxLength={500} />
            </Form.Item>
            <Hint error={save.error ?? all.error} />
            <Button type="primary" htmlType="submit" loading={save.isPending}>
              确认{actions[change.action]}
            </Button>
          </Form>
        </Modal>
      )}
    </section>
  );
}
