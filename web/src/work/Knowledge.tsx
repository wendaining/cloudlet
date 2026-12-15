import { useState } from 'react';
import { Button, Checkbox, Form, Input, Modal, Popconfirm, Select } from 'antd';
import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { Link, useNavigate, useParams } from 'react-router';
import { BookOpenText, Link2, Plus, Search } from 'lucide-react';
import type { Entry, Schema } from './api';
import { date } from './labels';
import { useChange, useTasks, useWorkspace } from './hooks';
import { EmptyState, Hint, Loading, Tags } from './Shared';
import f from './forms.module.css';
import s from './pages.module.css';

function EntryForm({
  entry,
  close,
  saved,
}: {
  entry?: Entry;
  close: () => void;
  saved: (e: Entry) => void;
}) {
  const { api } = useWorkspace();
  const [q, setQ] = useState('');
  const tasks = useTasks({ q: q || undefined });
  const save = useChange<Entry>(saved);
  const choices = tasks.data?.pages.flatMap((p) =>
    p.tasks.map((t) => ({ label: `#${t.number} ${t.title}`, value: t.id })),
  );
  return (
    <Modal
      title={entry ? '编辑知识' : '新建知识'}
      open
      onCancel={close}
      footer={null}
      width={620}
    >
      <Form<Schema['CreateWorkKnowledgeRequest']>
        layout="vertical"
        requiredMark={false}
        className={f.form}
        initialValues={entry}
        onFinish={(values) =>
          save.mutate(() =>
            entry
              ? api.editEntry(entry.id, {
                  title: values.title,
                  body: values.body,
                  tags: values.tags,
                  expected_version: entry.version,
                })
              : api.createEntry(values),
          )
        }
      >
        <Form.Item
          label="标题"
          name="title"
          rules={[{ required: true, whitespace: true }]}
        >
          <Input maxLength={200} autoFocus />
        </Form.Item>
        <Form.Item
          label="正文"
          name="body"
          rules={[{ required: true, whitespace: true }]}
        >
          <Input.TextArea
            rows={7}
            maxLength={50000}
            placeholder="写下验证方法、适用条件或交接时需要保留的结论。"
          />
        </Form.Item>
        {!entry && (
          <Form.Item label="来源任务" name="source_task_id">
            <Select
              allowClear
              options={choices}
              showSearch={{ filterOption: false, onSearch: setQ }}
              placeholder="选择来源任务"
            />
          </Form.Item>
        )}
        <Form.Item label="标签" name="tags">
          <Select mode="tags" maxCount={20} placeholder="输入后按回车" />
        </Form.Item>
        <Hint error={save.error ?? tasks.error} />
        <div className={f.footer}>
          <Button onClick={close}>取消</Button>
          <Button type="primary" htmlType="submit" loading={save.isPending}>
            保存知识
          </Button>
        </div>
      </Form>
    </Modal>
  );
}

function KnowledgeView({
  id,
  edit,
}: {
  id: string;
  edit: (item: Entry) => void;
}) {
  const { project, session, api, canWrite } = useWorkspace();
  const root = `/projects/${project.id}/knowledge`;
  const navigate = useNavigate();
  const save = useChange(() => navigate(root));
  const entry = useQuery({
    queryKey: ['work', session.user.id, project.id, 'entry', id],
    queryFn: () => api.entry(id),
  });
  if (entry.error) return <Hint error={entry.error} />;
  if (!entry.data) return <Loading />;
  const e = entry.data;
  const label = e.archived_at ? '恢复知识' : '归档知识';
  return (
    <article className={s.entry}>
      <Link className={s.mobileBack} to={root}>
        返回知识列表
      </Link>
      <h2>{e.title}</h2>
      <div className={s.entryMeta}>
        <span>
          版本 {e.version} / 更新于 {date(e.updated_at)}
        </span>
        {e.archived_at && <b>已归档</b>}
      </div>
      <Tags tags={e.tags} />
      <p className={s.prose}>{e.body}</p>
      {e.source_task_id && (
        <Link
          className={s.reference}
          to={`/projects/${project.id}/tasks/${e.source_task_id}`}
        >
          <Link2 size={14} /> 打开来源任务
        </Link>
      )}
      {canWrite && (
        <div className={s.actions}>
          <Button onClick={() => edit(e)}>编辑知识</Button>
          <Popconfirm
            title={label + '？'}
            onConfirm={() =>
              save.mutate(() =>
                api.editEntry(id, {
                  expected_version: e.version,
                  archived: !e.archived_at,
                }),
              )
            }
          >
            <Button type="text" loading={save.isPending}>
              {label}
            </Button>
          </Popconfirm>
        </div>
      )}
      <Hint error={save.error} />
    </article>
  );
}

export default function Knowledge() {
  const { project, session, api, canWrite } = useWorkspace();
  const { entryID } = useParams();
  const navigate = useNavigate();
  const root = `/projects/${project.id}/knowledge`;
  const [q, setQ] = useState('');
  const [tag, setTag] = useState('');
  const [include, setInclude] = useState(false);
  const [editor, setEditor] = useState<Entry | 'new'>();
  const list = useInfiniteQuery({
    queryKey: [
      'work',
      session.user.id,
      project.id,
      'knowledge',
      q,
      tag,
      include,
    ],
    queryFn: ({ pageParam }) =>
      api.knowledge({
        q: q || undefined,
        tag: tag || undefined,
        cursor: pageParam,
        include_archived: include,
      }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (page) => page.next_cursor,
  });
  const items = list.data?.pages.flatMap((p) => p.entries) ?? [];
  const selected = entryID ?? items[0]?.id;
  return (
    <main className={s.page}>
      <div className={s.heading}>
        <h2>知识库</h2>
        {canWrite && (
          <Button
            type="primary"
            icon={<Plus size={16} />}
            onClick={() => setEditor('new')}
          >
            新建知识
          </Button>
        )}
      </div>
      <div className={s.filter}>
        <Input
          aria-label="搜索知识"
          prefix={<Search size={16} />}
          placeholder="搜索标题或正文"
          allowClear
          value={q}
          onChange={(e) => {
            setQ(e.target.value);
            navigate(root, { replace: true });
          }}
        />
        <Input
          style={{ maxWidth: 174 }}
          aria-label="标签筛选"
          placeholder="按标签筛选"
          value={tag}
          allowClear
          onChange={(e) => {
            setTag(e.target.value);
            navigate(root, { replace: true });
          }}
        />
        <Checkbox
          checked={include}
          onChange={(e) => {
            setInclude(e.target.checked);
            navigate(root);
          }}
        >
          包含已归档
        </Checkbox>
      </div>
      <Hint error={list.error} />
      {list.isPending ? (
        <Loading />
      ) : selected ? (
        <div className={s.columns} data-open={!!entryID}>
          <aside>
            {items.map((e) => (
              <Link
                key={e.id}
                to={root + '/' + e.id}
                className={s.block}
                aria-current={e.id === selected ? 'page' : undefined}
              >
                <strong>{e.title}</strong>
                <span>
                  {e.archived_at ? '已归档' : e.tags[0]}
                  <time>{date(e.updated_at)}</time>
                </span>
              </Link>
            ))}
            {list.hasNextPage && (
              <Button
                onClick={() => void list.fetchNextPage()}
                loading={list.isFetchingNextPage}
              >
                加载更多
              </Button>
            )}
          </aside>
          <KnowledgeView id={selected} key={selected} edit={setEditor} />
        </div>
      ) : (
        !list.error && (
          <EmptyState
            icon={<BookOpenText size={25} />}
            title={q || tag ? '没有匹配的知识' : '保存下一次可以复用的结论'}
            body={
              q || tag
                ? '尝试其他关键词或标签。'
                : '记录验收方法和来源任务，方便下一次接手。'
            }
          />
        )
      )}
      {editor && (
        <EntryForm
          entry={editor === 'new' ? undefined : editor}
          close={() => setEditor(undefined)}
          saved={(e) => {
            setEditor(undefined);
            setQ('');
            setTag('');
            navigate(root + '/' + e.id);
          }}
        />
      )}
    </main>
  );
}
