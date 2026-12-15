import { useState } from 'react';
import { Button, Input, Modal, Popconfirm } from 'antd';
import { BookOpenText, Plus, Search } from 'lucide-react';
import { Link } from 'react-router';
import type { Detail, Entry, Schema } from './api';
import { useChange, useKnowledge, useWorkspace } from './hooks';
import { activeRun } from './labels';
import { Hint, Loading } from './Shared';
import f from './forms.module.css';
import s from './taskKnowledge.module.css';

type Reference = Schema['WorkKnowledgeReference'];

function ReadVersion({ entry }: { entry: Entry | Reference }) {
  const { project } = useWorkspace();
  const root = `/projects/${project.id}`;
  const id = 'entry_id' in entry ? entry.entry_id : entry.id;
  const version =
    'entry_version' in entry ? entry.entry_version : entry.version;
  return (
    <>
      <h3 className={s.title}>{entry.title}</h3>
      <div className={s.sources}>
        <strong>第 {version} 版</strong>
        <Link to={`${root}/knowledge/${id}`}>查看知识条目</Link>
        {entry.source_task_id && (
          <Link to={`${root}/tasks/${entry.source_task_id}`}>来源任务</Link>
        )}
      </div>
      <p className={s.body}>{entry.body}</p>
    </>
  );
}

function Picker({ detail, close }: { detail: Detail; close: () => void }) {
  const { api, project } = useWorkspace();
  const [q, setQ] = useState('');
  const list = useKnowledge(q);
  const items = list.data?.pages.flatMap((p) => p.entries) ?? [];
  const [selection, select] = useState<{ entry: Entry; version: number }>();
  const change = useChange(close);
  const stale = selection && selection.version !== detail.task.version;
  return (
    <Modal open title="引用知识" onCancel={close} footer={null} width={560}>
      {selection ? (
        <>
          <ReadVersion entry={selection.entry} />
          <p className={f.note}>
            {stale
              ? '任务已更新，请重新选择知识。'
              : '后续执行会读取此版本。知识条目更新或归档后，引用内容保持不变。'}
          </p>
          <Hint error={change.error} />
          <div className={f.footer}>
            <Button
              disabled={change.isPending}
              onClick={() => {
                change.reset();
                select(undefined);
                void list.refetch();
              }}
            >
              重新选择
            </Button>
            <Button
              type="primary"
              loading={change.isPending}
              disabled={stale}
              onClick={() =>
                change.mutate(() =>
                  api.pinKnowledge(detail.task.id, {
                    entry_id: selection.entry.id,
                    entry_version: selection.entry.version,
                    expected_version: selection.version,
                  }),
                )
              }
            >
              确认引用
            </Button>
          </div>
        </>
      ) : (
        <>
          <p className={f.note}>
            每项任务最多引用 5 条知识，标题和正文合计不超过 16000 个字符。
          </p>
          <Input
            allowClear
            autoFocus
            aria-label="搜索知识"
            placeholder="搜索标题或正文"
            prefix={<Search size={16} />}
            value={q}
            onChange={(e) => setQ(e.target.value)}
          />
          <Hint error={list.error} />
          {list.isPending ? (
            <Loading />
          ) : !list.error && !items.length ? (
            <p className={f.note}>
              {q ? (
                '没有匹配的知识。'
              ) : (
                <>
                  暂无可选知识。
                  <Link to={`/projects/${project.id}/knowledge`}>
                    前往知识库
                  </Link>
                </>
              )}
            </p>
          ) : (
            <div className={s.list}>
              {items.map((entry) => {
                const pinned = detail.knowledge.some(
                  (r) => r.entry_id === entry.id,
                );
                return (
                  <button
                    key={entry.id}
                    disabled={pinned}
                    onClick={() =>
                      select({ entry, version: detail.task.version })
                    }
                  >
                    <strong>{entry.title}</strong>
                    <small>
                      {pinned ? '已引用' : `第 ${entry.version} 版`}
                    </small>
                    <span>{entry.body}</span>
                  </button>
                );
              })}
              {list.hasNextPage && (
                <Button
                  loading={list.isFetchingNextPage}
                  onClick={() => void list.fetchNextPage()}
                >
                  加载更多
                </Button>
              )}
            </div>
          )}
        </>
      )}
    </Modal>
  );
}

export function TaskKnowledge({ detail }: { detail: Detail }) {
  const { canWrite, api } = useWorkspace();
  const { task, knowledge } = detail;
  const editable =
    canWrite &&
    !activeRun(detail.runs) &&
    !['closed', 'done'].includes(task.status);
  const [open, setOpen] = useState<{ id: string; version: number } | 'new'>();
  const reference =
    open && open !== 'new' && knowledge.find((item) => item.id === open.id);
  const remove = useChange(() => setOpen(undefined));
  if (!editable && !knowledge.length) return null;
  return (
    <section className={s.references} aria-label="任务引用的知识">
      {knowledge.map((item) => (
        <button
          key={item.id}
          onClick={() => {
            remove.reset();
            setOpen({ id: item.id, version: task.version });
          }}
        >
          <BookOpenText size={15} />
          <span>{item.title}</span>
          <small>第 {item.entry_version} 版</small>
        </button>
      ))}
      {editable && knowledge.length < 5 && (
        <button onClick={() => setOpen('new')}>
          {knowledge.length ? <Plus size={15} /> : <BookOpenText size={15} />}
          引用知识
        </button>
      )}
      {editable && open === 'new' && (
        <Picker detail={detail} close={() => setOpen(undefined)} />
      )}
      {reference && (
        <Modal
          open
          title="已引用的知识"
          onCancel={() => setOpen(undefined)}
          footer={null}
          width={560}
        >
          <ReadVersion entry={reference} />
          <Hint error={remove.error} />
          {editable && (
            <div className={f.footer}>
              <Popconfirm
                title="从任务移除这条引用？"
                description="后续执行将不再读取这条知识。"
                okText="确认移除"
                onConfirm={() =>
                  remove.mutate(() =>
                    api.unpinKnowledge(task.id, reference.id, open.version),
                  )
                }
              >
                <Button danger loading={remove.isPending}>
                  移除引用
                </Button>
              </Popconfirm>
            </div>
          )}
        </Modal>
      )}
    </section>
  );
}
