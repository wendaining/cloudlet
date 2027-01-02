import { useEffect, useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Button, Modal, Select, Tabs } from 'antd';
import {
  Camera,
  GitBranch,
  GitMerge,
  MessagesSquare,
  MonitorPlay,
} from 'lucide-react';
import { useWorkspace } from './hooks';
import type { PlanNode, Task, Schema } from './api';
import { Hint, Loading } from './Shared';
import { date } from './labels';
import s from './workspace.module.css';

type Entry = Schema['WorkspaceRecord'];
function useRecords(task: Task) {
  const { session, api } = useWorkspace();
  return useQuery({
    queryKey: ['work', session.user.id, task.project_id, 'workspace', task.id],
    queryFn: () => api.workspace(task.id),
    refetchInterval: (q) => (q.state.error ? false : 5000),
  });
}
const shot = (task: Task, r: Entry) =>
  '/api/v1/projects/' +
  task.project_id +
  '/tasks/' +
  task.id +
  '/workspace/' +
  r.id +
  '/screenshot?v=' +
  r.screenshot;
function Transcript({ records }: { records: Entry[] }) {
  const events = records.filter((r) => !r.commit);
  const names = Array.from(new Set(events.map((r) => r.event.thread)));
  const [who, choose] = useState<string>();
  const [all, setAll] = useState(false);
  const matches = events.filter(
    ({ event: e }) => !who || e.thread === who || e.target === who,
  );
  const visible = all ? matches : matches.slice(0, 80);
  if (!events.length) return null;
  return (
    <div className={s.trace}>
      <div className={s.line}>
        <MessagesSquare size={15} />
        <b>协作记录</b>
        <Select
          aria-label="筛选子任务"
          size="small"
          allowClear
          placeholder="所有 Agent"
          value={who}
          onChange={choose}
          options={names.map((value) => ({
            value,
            label: value === 'main' ? '主 Agent' : value,
          }))}
        />
      </div>
      <div className={s.children}>
        {names
          .filter((n) => n !== 'main')
          .map((name) => {
            const last = events.find(
              (e) => e.event.thread === name || e.event.target === name,
            )!;
            return (
              <button
                key={name}
                onClick={() => choose(who === name ? undefined : name)}
                aria-pressed={name === who}
              >
                <span>{name}</span>
                {last.event.summary}
              </button>
            );
          })}
      </div>
      <ol>
        {visible.map((r) => (
          <li key={r.id} data-kind={r.event.kind}>
            <time>
              {new Date(r.created_at).toLocaleTimeString('zh-CN', {
                hour12: false,
              })}
            </time>
            <div>
              <b>{r.event.thread === 'main' ? '主 Agent' : r.event.thread}</b>
              {r.event.target && <span> 与 {r.event.target}</span>}
              <p>{r.event.summary}</p>
              {r.event.detail && r.event.detail.trim() !== 'unknown' && (
                <pre>{r.event.detail}</pre>
              )}
            </div>
          </li>
        ))}
      </ol>
      {!all && visible.length < matches.length && (
        <Button size="small" onClick={() => setAll(true)}>
          查看更早的 {matches.length - visible.length} 条记录
        </Button>
      )}
    </div>
  );
}

function Interactive({
  html,
  task,
  record,
}: {
  html: string;
  task: Task;
  record: Entry;
}) {
  const { api, session } = useWorkspace();
  const frame = useRef<HTMLIFrameElement>(null);
  const [nonce] = useState(() => crypto.randomUUID().replaceAll('-', ''));
  const count = useQuery({
    queryKey: ['work', session.user.id, task.id, record.id, 'votes'],
    queryFn: () => api.votes(task.id, record.id),
  });
  const client = useQueryClient();
  const vote = useMutation({
    mutationFn: () => api.vote(task.id, record.id),
    onSuccess: (r) =>
      client.setQueryData(
        ['work', session.user.id, task.id, record.id, 'votes'],
        r,
      ),
  });
  const send = () =>
    frame.current?.contentWindow?.postMessage(
      {
        nonce,
        value: count.data?.value,
        active: !vote.isPending && !vote.error,
      },
      '*',
    );
  useEffect(() => {
    function listen(e: MessageEvent) {
      if (e.source !== frame.current?.contentWindow || e.data?.nonce !== nonce)
        return;
      if (e.data.kind === 'vote' && !vote.isPending && !vote.error)
        vote.mutate();
    }
    window.addEventListener('message', listen);
    send();
    return () => window.removeEventListener('message', listen);
  });
  const script = `<script nonce="${nonce}">document.addEventListener('DOMContentLoaded',()=>{
 const button=document.querySelector('#vote'),count=document.querySelector('#count');
 if(!button||!count)return;
 button.disabled=true;
 window.addEventListener('message',event=>{if(event.source!==parent||event.data?.nonce!=='${nonce}')return;
 count.textContent=String(event.data.value);button.disabled=!event.data.active});
 button.addEventListener('click',e=>{e.preventDefault();if(e.isTrusted){button.disabled=true;parent.postMessage({kind:'vote',nonce:'${nonce}'},'*')}});
 });</script>`;
  return (
    <>
      <Hint error={vote.error ?? count.error} />
      {count.data && (
        <iframe
          ref={frame}
          title="互动投票"
          sandbox="allow-scripts"
          onLoad={send}
          className={s.frame}
          srcDoc={documentHTML(html, nonce, script)}
        />
      )}
    </>
  );
}
function documentHTML(html: string, nonce = '', script = '') {
  const policy =
    "default-src 'none'; base-uri 'none'; form-action 'none'; img-src data:; style-src 'unsafe-inline'; script-src " +
    (nonce ? "'nonce-" + nonce + "'" : "'none'");
  return (
    '<!doctype html><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="' +
    policy +
    '">' +
    script +
    html
  );
}
function Inspect({
  task,
  record,
  active,
  close,
  initial,
}: {
  task: Task;
  record: Entry;
  active: boolean;
  close: () => void;
  initial: string;
}) {
  const { session, api } = useWorkspace();
  const [file, select] = useState<string>();
  const files = useQuery({
    queryKey: ['work', session.user.id, task.id, 'files', record.id],
    queryFn: () => api.files(task.id, record.id),
  });
  const data = files.data;
  const names = Object.keys(data?.files ?? {}).sort();
  const path = file ?? names[0];
  const html = data?.files['index.html'];
  return (
    <Modal
      open
      title={
        task.title +
        ' · ' +
        record.commit?.slice(0, 10) +
        (active ? ' · HEAD' : ' · 只读')
      }
      onCancel={close}
      width={1050}
      footer={null}
    >
      {files.isPending && <Loading />}
      <Hint error={files.error} />
      {data && (
        <Tabs
          defaultActiveKey={initial}
          destroyOnHidden
          items={[
            ...(html
              ? [
                  {
                    key: 'preview',
                    label: active ? '互动预览' : '只读预览',
                    children: active ? (
                      <Interactive task={task} record={record} html={html} />
                    ) : (
                      <iframe
                        sandbox=""
                        title="历史只读预览"
                        className={s.frame}
                        srcDoc={documentHTML(html)}
                      />
                    ),
                  },
                ]
              : []),
            {
              key: 'code',
              label: '代码',
              children: (
                <>
                  <Select
                    aria-label="源文件"
                    value={path}
                    onChange={select}
                    options={names.map((value) => ({ value, label: value }))}
                  />
                  <pre className={s.code}>{data.files[path]}</pre>
                </>
              ),
            },
            {
              key: 'diff',
              label: '变更',
              children: (
                <pre className={s.code}>
                  {data.diff || '该版本没有文件差异'}
                </pre>
              ),
            },
            {
              key: 'screen',
              label: '截图',
              children: record.screenshot ? (
                <img
                  className={s.shot}
                  alt={task.title + ' 验收截图'}
                  src={shot(task, record)}
                />
              ) : (
                <p>尚未保存截图</p>
              ),
            },
            {
              key: 'trace',
              label: '执行记录',
              children: <RunTrace task={task} id={record.run_id} />,
            },
          ]}
        />
      )}
    </Modal>
  );
}
function RunTrace({ task, id }: { task: Task; id: string }) {
  const data = useRecords(task);
  return (
    <>
      <p>执行编号 {id}</p>
      <Hint error={data.error} />
      <Transcript
        records={(data.data?.records ?? []).filter((row) => row.run_id === id)}
      />
    </>
  );
}

function Version({
  task,
  record: r,
  head,
  compare = false,
}: {
  task: Task;
  record: Entry;
  head: boolean;
  compare?: boolean;
}) {
  const [initial, setInitial] = useState<string>();
  const { api, canWrite } = useWorkspace();
  const client = useQueryClient();
  const action = useMutation({
    mutationFn: (vote: boolean) => api.capture(task.id, r.id, vote),
    onSuccess: () => client.invalidateQueries({ queryKey: ['work'] }),
  });
  const active = head && r.event.kind === 'version';
  return (
    <div className={s.version}>
      <div className={s.line}>
        {r.parents && r.parents.length > 1 ? (
          <GitMerge size={15} />
        ) : (
          <GitBranch size={15} />
        )}
        <button
          className={s.sha}
          onClick={() => setInitial('code')}
          title={r.commit}
        >
          {r.commit?.slice(0, 10)}
        </button>
        {head && <b>HEAD</b>}
        <span>{r.agent}</span>
        <span>{date(r.created_at)}</span>
      </div>
      {r.parents?.length ? (
        <small>父提交 {r.parents.map((p) => p.slice(0, 9)).join('、')}</small>
      ) : null}
      {compare &&
        (r.screenshot ? (
          <img
            className={s.shot}
            src={shot(task, r)}
            alt={task.title + ' 真实截图'}
          />
        ) : (
          <div className={s.empty}>尚未采集截图</div>
        ))}
      <div className={s.line}>
        <Button size="small" onClick={() => setInitial('diff')}>
          查看差异
        </Button>
        {r.commit && (
          <Button
            size="small"
            type={compare ? 'primary' : 'default'}
            icon={<MonitorPlay size={14} />}
            onClick={() => setInitial('preview')}
          >
            {active ? '互动预览' : '只读预览'}
          </Button>
        )}
        {active && canWrite && (
          <>
            <Button
              size="small"
              icon={<Camera size={14} />}
              disabled={action.isPending}
              loading={action.isPending && !action.variables}
              onClick={() => action.mutate(false)}
            >
              采集截图
            </Button>
            <Button
              size="small"
              loading={action.isPending && action.variables}
              disabled={action.isPending}
              onClick={() => action.mutate(true)}
            >
              投票验收
            </Button>
          </>
        )}
      </div>
      {r.verified_at && (
        <p className={s.verified}>已通过投票验收 · {date(r.verified_at)}</p>
      )}
      <Hint error={action.error} />
      {initial && (
        <Inspect
          task={task}
          record={r}
          active={active}
          initial={initial}
          close={() => setInitial(undefined)}
        />
      )}
    </div>
  );
}

export function TaskArchive({
  task,
  compact = false,
}: {
  task: Task;
  compact?: boolean;
}) {
  const data = useRecords(task);
  if (data.isPending) return <Loading />;
  if (data.error) return <Hint error={data.error} />;
  if (!data.data.records.length)
    return compact ? <p>当前账号暂无可访问的工作记录。</p> : null;
  const versions = data.data.records.filter((r) => r.commit);
  return (
    <section className={s.archive} aria-label="子任务与版本">
      <Transcript records={data.data.records} />
      {versions.length > 0 && (
        <details open={compact}>
          <summary>版本树 · {versions.length} 个提交</summary>
          {versions.map((r, i) => (
            <Version key={r.id} task={task} record={r} head={i === 0} />
          ))}
        </details>
      )}
    </section>
  );
}
function Choice({
  nodes,
  index,
  task,
  choose,
  other,
  history,
}: {
  nodes: PlanNode[];
  index: number;
  task: Task;
  choose: (id: string) => void;
  other: string;
  history: ReturnType<typeof useRecords>;
}) {
  const commits = history.data?.records.filter((entry) => entry.commit) ?? [];
  const [selected, setSelected] = useState<string>();
  const current = commits.find((c) => c.id === selected) ?? commits[0];
  return (
    <section className={s.choice}>
      <Select
        aria-label={'方案 ' + (index + 1)}
        value={task.id}
        onChange={choose}
        options={nodes.map((n) => ({
          label: n.task.title,
          value: n.task.id,
          disabled: n.task.id === other,
        }))}
      />
      <Hint error={history.error} />
      {commits.length > 0 && (
        <Select
          aria-label={'查看提交 ' + (index + 1)}
          value={current?.id}
          onChange={setSelected}
          options={commits.map((c, i) => ({
            label:
              (c.event.kind === 'base'
                ? '起始版本 · '
                : i === 0
                  ? 'HEAD · '
                  : '历史版本 · ') +
              c.commit?.slice(0, 10) +
              ' · ' +
              date(c.created_at),
            value: c.id,
          }))}
        />
      )}
      {history.isPending ? (
        <Loading />
      ) : current ? (
        <Version
          key={current.id}
          task={task}
          record={current}
          head={current.id === commits[0]?.id}
          compare
        />
      ) : (
        <p>等待已授权的页面交付。</p>
      )}
    </section>
  );
}

export function Compare({
  nodes,
  close,
}: {
  nodes: PlanNode[];
  close: () => void;
}) {
  const [selectedLeft, chooseLeft] = useState(nodes[0].task.id);
  const [selectedRight, chooseRight] = useState(nodes[1].task.id);
  const left =
    nodes.find((n) => n.task.id === selectedLeft)?.task ?? nodes[0].task;
  const right =
    nodes.find((n) => n.task.id === selectedRight)?.task ?? nodes[1].task;
  const a = useRecords(left),
    b = useRecords(right);
  const base = a.data?.records.find((r) => r.event.kind === 'base')?.commit;
  const common =
    base &&
    base === b.data?.records.find((r) => r.event.kind === 'base')?.commit;
  return (
    <Modal open title="比较方案" footer={null} onCancel={close} width={1240}>
      {common && (
        <div className={s.root}>
          <GitBranch size={16} />
          共同起点 <code title={base}>{base.slice(0, 10)}</code>
        </div>
      )}
      <div className={s.compare} data-linked={!!common}>
        <Choice
          key={'left' + left.id}
          task={left}
          choose={chooseLeft}
          other={right.id}
          history={a}
          nodes={nodes}
          index={0}
        />
        <Choice
          key={'right' + right.id}
          task={right}
          choose={chooseRight}
          other={left.id}
          history={b}
          nodes={nodes}
          index={1}
        />
      </div>
    </Modal>
  );
}
