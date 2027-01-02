import { useRef, useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import {
  Button,
  Checkbox,
  Form,
  Input,
  InputNumber,
  Modal,
  Select,
  Segmented,
} from 'antd';
import { FileUp, GitFork, Plus, Trash2, UserRoundCheck } from 'lucide-react';
import type { PlanDetail, Task } from './api';
import { useChange, useExecutors, useTasks, useWorkspace } from './hooks';
import { options, priorityText } from './labels';
import {
  executorPattern,
  planInputs,
  unavailableBlockers,
  type DraftTask,
} from './plan';
import { Hint } from './Shared';
import s from './planForm.module.css';

type Settings = {
  title: string;
  agents: string[];
  max_parallel: number;
  instructions?: string;
  paused: boolean;
};

export default function PlanForm({
  close,
  saved,
}: {
  close: () => void;
  saved: (detail: PlanDetail) => void;
}) {
  const workspace = useWorkspace();
  const { api } = workspace;
  const contacts = useExecutors(workspace);
  const [form] = Form.useForm<Settings>();
  const agents = Form.useWatch('agents', form) ?? [];
  const [requestID, setRequestID] = useState<string>(() => crypto.randomUUID());
  const fileInput = useRef<HTMLInputElement>(null);
  const save = useChange<PlanDetail>(saved);
  const nextID = useRef(1);
  const [items, setItems] = useState<DraftTask[]>([]);
  const [selected, select] = useState<number>();
  const [mode, setMode] = useState('new');
  const [lines, setLines] = useState('');
  const [search, setSearch] = useState('');
  const [chosen, setChosen] = useState<Task[]>([]);
  const [problem, setProblem] = useState('');
  const [allReviews, setAllReviews] = useState(false);
  const importer = useMutation({
    mutationFn: async (file: File) => {
      if (file.size > 256 * 1024) throw new Error('任务组文件超过 256 KiB');
      const { readPlanTemplate } = await import('./planTemplate');
      const json = new TextDecoder('utf-8', { fatal: true }).decode(
        await file.arrayBuffer(),
      );
      return readPlanTemplate(json);
    },
    onSuccess: ({ settings, items, requestID }) => {
      form.setFieldsValue(settings);
      setRequestID(requestID ?? crypto.randomUUID());
      setItems(items);
      nextID.current = items.length + 1;
      select(items[0].id);
      setProblem('');
    },
  });
  const current = items.find((t) => t.id === selected);
  const available = useTasks(
    { plan_candidate: true, q: search || undefined },
    mode === 'existing',
  );
  const candidates =
    available.data?.pages
      .flatMap((p) => p.tasks)
      .filter((t) => !items.some((i) => i.source?.id === t.id)) ?? [];
  const pending = lines
    .split(/\r?\n/u)
    .map((line) => line.trim())
    .filter(Boolean);

  function add(rows: { title: string; source?: Task }[]) {
    if (items.length + rows.length > 200) {
      setProblem('每组最多分派 200 项任务');
      return;
    }
    const added = rows.map(({ title, source }) => {
      const id = nextID.current++;
      return {
        id,
        key: 't' + id,
        title,
        source,
        review: allReviews,
        description: source?.description ?? '',
        priority: source?.priority ?? 'normal',
        dependencies: [],
      };
    });
    setItems([...items, ...added]);
    select(added[0].id);
    if (mode === 'new') setLines('');
    else {
      setChosen([]);
      setSearch('');
    }
    setProblem('');
  }
  function edit(changes: Partial<DraftTask>) {
    setItems(
      items.map((item) =>
        item.id === selected ? { ...item, ...changes } : item,
      ),
    );
    setProblem('');
  }
  function remove(item: DraftTask) {
    const required = items.find((t) => t.dependencies.includes(item.id));
    if (required) {
      setProblem('请先在「' + required.title + '」中移除这项前置任务');
      return;
    }
    const rest = items.filter((t) => t.id !== item.id);
    setItems(rest);
    select(rest[0]?.id);
    setProblem('');
  }
  function submit(settings: Settings) {
    if (pending.length || chosen.length) {
      setMode(pending.length ? 'new' : 'existing');
      setProblem('请先将待添加的任务加入清单');
      return;
    }
    if (items.some((t) => t.agent && !settings.agents.includes(t.agent))) {
      setProblem('请检查各项任务指定的执行端是否都在本组中');
      return;
    }
    setProblem('');
    save.mutate(() =>
      api.createPlan({
        ...settings,
        request_id: requestID,
        tasks: planInputs(items),
      }),
    );
  }
  const toggleAll = (checked: boolean) => {
    setAllReviews(checked);
    setItems(items.map((item) => ({ ...item, review: checked })));
  };
  const checked = items.length ? items.every((t) => t.review) : allReviews;
  const count = items.reduce((n, t) => n + t.dependencies.length, 0);
  return (
    <Modal
      open
      title="新建任务组"
      width={900}
      onCancel={close}
      footer={null}
      mask={{ closable: false }}
      className={s.modal}
    >
      <Form
        form={form}
        layout="vertical"
        requiredMark={false}
        initialValues={{ agents: ['codex'], max_parallel: 2, paused: false }}
        onFinish={submit}
        disabled={save.isPending || importer.isPending}
        className={s.form}
      >
        {!items.length && !pending.length && !chosen.length && (
          <div className={s.importFile}>
            <input
              ref={fileInput}
              type="file"
              hidden
              aria-label="任务组 JSON 文件"
              accept=".json,application/json"
              onChange={(event) => {
                const file = event.target.files?.[0];
                event.target.value = '';
                if (file) importer.mutate(file);
              }}
            />
            <Button
              icon={<FileUp size={15} />}
              loading={importer.isPending}
              onClick={() => fileInput.current?.click()}
            >
              导入 JSON
            </Button>
            <Hint error={importer.error} />
          </div>
        )}
        <div className={s.settings}>
          <Form.Item
            name="title"
            label="任务组名称"
            rules={[
              { required: true, whitespace: true, message: '请输入任务组名称' },
            ]}
          >
            <Input maxLength={200} placeholder="例如，核对发布版本" autoFocus />
          </Form.Item>
          <Form.Item
            name="agents"
            label="执行端"
            rules={[
              {
                type: 'array',
                required: true,
                min: 1,
                max: 32,
                message: '请选择 1 至 32 个执行端',
              },
              {
                validator: (_, value: string[]) =>
                  value?.every((a) => executorPattern.test(a))
                    ? Promise.resolve()
                    : Promise.reject(new Error('请检查执行端名称')),
              },
            ]}
          >
            <Select
              mode="tags"
              tokenSeparators={[',', '，', ' ']}
              placeholder="输入名称后按回车"
              maxTagCount="responsive"
              options={contacts.data?.executors.map((item) => ({
                value: item.agent,
                label: item.agent,
              }))}
            />
          </Form.Item>
          <Form.Item
            name="max_parallel"
            label="并发上限"
            rules={[
              {
                required: true,
                type: 'number',
                min: 1,
                max: 32,
                message: '请输入 1 至 32',
              },
            ]}
          >
            <InputNumber min={1} max={32} precision={0} />
          </Form.Item>
        </div>
        <Hint error={contacts.error} />
        <Form.Item name="instructions" label="共同要求">
          <Input.TextArea
            autoSize={{ minRows: 1, maxRows: 4 }}
            placeholder="每个 Agent 都会收到，例如在完成结果中写明构建编号"
            maxLength={4000}
          />
        </Form.Item>
        <div className={s.line}>
          <Segmented
            value={mode}
            options={[
              { value: 'new', label: '批量输入' },
              { value: 'existing', label: '已有任务' },
            ]}
            onChange={(value) => setMode(value)}
          />
          <Checkbox
            checked={checked}
            indeterminate={!checked && items.some((t) => t.review)}
            onChange={(e) => toggleAll(e.target.checked)}
          >
            全部人工验收
          </Checkbox>
        </div>
        {mode === 'new' ? (
          <div className={s.add}>
            <Input.TextArea
              value={lines}
              aria-label="批量任务标题"
              placeholder="每行一个任务，例如核对目录版本"
              autoSize={{ minRows: 2, maxRows: 6 }}
              onChange={(e) => setLines(e.target.value)}
            />
            <Button
              icon={<Plus size={15} />}
              disabled={!pending.length}
              onClick={() => add(pending.map((title) => ({ title })))}
            >
              加入清单{pending.length ? ' ' + pending.length : ''}
            </Button>
          </div>
        ) : (
          <>
            <div className={s.add}>
              <Select<string[]>
                placeholder="按名称选择已有任务"
                aria-label="已有任务"
                mode="multiple"
                value={chosen.map((t) => t.id)}
                maxTagCount="responsive"
                style={{ width: '100%' }}
                showSearch={{
                  filterOption: false,
                  onSearch: setSearch,
                  searchValue: search,
                }}
                loading={available.isFetching}
                options={[
                  ...chosen,
                  ...candidates.filter(
                    (t) => !chosen.some((c) => c.id === t.id),
                  ),
                ].map((t) => ({
                  value: t.id,
                  label: '#' + t.number + ' ' + t.title,
                }))}
                onSelect={(id: string) => {
                  const task = candidates.find((t) => t.id === id);
                  if (task) setChosen([...chosen, task]);
                  setSearch('');
                }}
                onDeselect={(id: string) =>
                  setChosen(chosen.filter((t) => t.id !== id))
                }
              />
              <Button
                icon={<Plus size={15} />}
                disabled={!chosen.length}
                onClick={() =>
                  add(chosen.map((source) => ({ title: source.title, source })))
                }
              >
                加入清单{chosen.length ? ' ' + chosen.length : ''}
              </Button>
              {available.hasNextPage && (
                <Button
                  loading={available.isFetchingNextPage}
                  onClick={() => void available.fetchNextPage()}
                >
                  加载更多
                </Button>
              )}
            </div>
            <Hint error={available.error} />
          </>
        )}
        {current && (
          <div className={s.split}>
            <div aria-label="任务清单" className={s.list}>
              {items.map((t) => (
                <button
                  type="button"
                  className={s.row}
                  key={t.id}
                  aria-pressed={t.id === selected}
                  onClick={() => {
                    select(t.id);
                    setProblem('');
                  }}
                >
                  <b>{t.title || '填写标题'}</b>
                  <span>
                    {t.key} ·{' '}
                    {t.assignee_id
                      ? workspace.members.find(
                          (m) => m.user_id === t.assignee_id,
                        )?.email
                      : t.agent || '共享领取'}
                  </span>
                  {t.dependencies.length > 0 && (
                    <span>
                      <GitFork size={13} />
                      {t.dependencies.length} 项前置
                    </span>
                  )}
                  {t.review && (
                    <UserRoundCheck size={15} aria-label="人工验收" />
                  )}
                </button>
              ))}
            </div>
            <TaskEditor
              key={current.id}
              current={current}
              items={items}
              agents={agents}
              edit={edit}
              remove={() => remove(current)}
            />
          </div>
        )}
        {problem && (
          <p role="alert" className={s.error}>
            {problem}
          </p>
        )}
        <Hint error={save.error} />
        <div className={s.footer}>
          <span>
            {items.length} 项任务，{count} 条依赖
          </span>
          <Form.Item name="paused" valuePropName="checked" noStyle>
            <Checkbox>创建后暂停领取</Checkbox>
          </Form.Item>
          <Button onClick={close}>取消</Button>
          <Button
            type="primary"
            htmlType="submit"
            loading={save.isPending}
            disabled={!items.length}
          >
            创建任务组
          </Button>
        </div>
      </Form>
    </Modal>
  );
}

function TaskEditor({
  current,
  items,
  agents,
  edit,
  remove,
}: {
  current: DraftTask;
  items: DraftTask[];
  agents: string[];
  edit: (changes: Partial<DraftTask>) => void;
  remove: () => void;
}) {
  const { members } = useWorkspace();
  const blocked = unavailableBlockers(items, current.id);
  return (
    <section className={s.editor} aria-label="编辑分派">
      <div className={s.line}>
        <b>
          {current.source ? '已有任务 #' + current.source.number : '任务设置'}
        </b>
        <Button
          type="text"
          danger
          size="small"
          icon={<Trash2 size={14} />}
          onClick={remove}
        >
          移出清单
        </Button>
      </div>
      <div className={s.pair}>
        <label>
          任务标识
          <Input
            value={current.key}
            maxLength={64}
            onChange={(e) => edit({ key: e.target.value })}
          />
        </label>
        <label>
          标题
          <Input
            value={current.title}
            readOnly={!!current.source}
            maxLength={200}
            onChange={(e) => edit({ title: e.target.value })}
          />
        </label>
      </div>
      <label>
        任务说明
        <Input.TextArea
          readOnly={!!current.source}
          autoSize={{ minRows: 2, maxRows: 5 }}
          value={current.description}
          onChange={(e) => edit({ description: e.target.value })}
        />
      </label>
      <div className={s.pair}>
        <label>
          优先级
          <Select
            aria-label="优先级"
            disabled={!!current.source}
            value={current.priority}
            options={options(priorityText)}
            onChange={(value) => edit({ priority: value })}
          />
        </label>
        <label>
          指定执行端
          <Select
            disabled={!!current.assignee_id}
            aria-label="指定执行端"
            allowClear
            placeholder={current.assignee_id ? '成员认领后选择' : '共享领取'}
            value={current.agent}
            options={agents.map((value) => ({ label: value, value }))}
            onChange={(value) => edit({ agent: value })}
          />
        </label>
      </div>
      <label>
        分派给成员
        <Select
          aria-label="分派给成员"
          allowClear
          showSearch={{ optionFilterProp: 'label' }}
          placeholder="由我分派执行"
          value={current.assignee_id}
          options={members
            .filter((m) => m.role !== 'viewer')
            .map((m) => ({ value: m.user_id, label: m.email }))}
          onChange={(value) => edit({ assignee_id: value, agent: undefined })}
        />
      </label>
      <label>
        前置任务
        <Select
          aria-label="前置任务"
          mode="multiple"
          value={current.dependencies}
          allowClear
          showSearch={{ optionFilterProp: 'label' }}
          placeholder="可选，全部完成后再开始"
          options={items
            .filter((item) => !blocked.has(item.id))
            .map((item) => ({
              value: item.id,
              label: item.title + ' (' + item.key + ')',
            }))}
          onChange={(dependencies) => edit({ dependencies })}
        />
      </label>
      <Checkbox
        checked={current.review}
        onChange={(e) => edit({ review: e.target.checked })}
      >
        完成前由我验收
      </Checkbox>
    </section>
  );
}
