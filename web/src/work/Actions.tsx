import { useState } from 'react';
import {
  Button,
  Dropdown,
  Form,
  Input,
  InputNumber,
  Modal,
  Select,
  Switch,
} from 'antd';
import {
  Bot,
  Ellipsis,
  MessageSquareText,
  Pencil,
  Square,
  UserRound,
} from 'lucide-react';
import { useChange, useWorkspace } from './hooks';
import { type Detail, type Run, type Schema, type Task } from './api';
import { actionText, activeRun, kindText, options } from './labels';
import { Hint } from './Shared';
import { TaskForm } from './TaskForm';
import { ExecutorField } from './Executors';
import s from './forms.module.css';

type Action = Schema['WorkTaskAction'] | 'queue' | 'cancel' | 'ask' | 'edit';
const titles: Record<Action, string> = {
  ...actionText,
  queue: '交给 Agent',
  cancel: '取消执行',
  ask: '发起请求',
  edit: '编辑任务',
};
type ActionFormValues = Schema['TransitionWorkTaskRequest'] & {
  agent: string;
  retries: number;
  until: string;
  reason: string;
  recipient_id: string;
  kind: Schema['WorkRequestKind'];
  body: string;
  title: string;
  blocking: boolean;
  options?: string[];
};

export function Actions({ detail }: { detail: Detail }) {
  const { members, canWrite, session, api, isOwner } = useWorkspace();
  const { task, runs, available_actions: actions } = detail;
  const [dialog, setDialog] = useState<{
    action: Action;
    task: Task;
    run?: Run;
  }>();
  const run = activeRun(runs);
  const [form] = Form.useForm<ActionFormValues>();
  const mutation = useChange(() => setDialog(undefined));
  const requestKind = Form.useWatch('kind', form);
  const people = members.map((m) => ({ value: m.user_id, label: m.email }));
  if (!canWrite) return null;
  const mine = !task.owner_id || task.owner_id === session.user.id;
  const queue =
    !detail.evaluation_source_id &&
    (!detail.plan ||
      (detail.plan.assignee_id
        ? !!detail.plan.accepted_at &&
          detail.plan.assignee_id === session.user.id
        : detail.plan.created_by === session.user.id)) &&
    !detail.requests.some((q) => q.review_run_id && q.status === 'open') &&
    mine &&
    !run &&
    (task.status === 'ready' ||
      (task.status === 'waiting' && !task.waiting_reason) ||
      (task.status === 'parked' && task.parked_until) ||
      task.status === 'human_review');
  if (
    detail.plan?.assignee_id &&
    !detail.plan.accepted_at &&
    !['closed', 'done'].includes(task.status)
  ) {
    return mine ? (
      <>
        <Button
          type="primary"
          loading={mutation.isPending}
          onClick={() =>
            mutation.mutate(() =>
              api.transition(task.id, {
                action: 'accept_card',
                expected_version: task.version,
              }),
            )
          }
        >
          认领任务
        </Button>
        <Hint error={mutation.error} />
      </>
    ) : (
      <span>等待负责人认领</span>
    );
  }
  const primary: Action | undefined = run
    ? run.requested_by === session.user.id || isOwner
      ? 'cancel'
      : undefined
    : detail.plan?.assignee_id && !mine
      ? undefined
      : queue
        ? 'queue'
        : actions.includes('complete')
          ? 'complete'
          : actions.includes('reopen')
            ? 'reopen'
            : actions.includes('resume')
              ? 'resume'
              : actions.includes('start')
                ? 'start'
                : undefined;
  const items: { key: Action; label: string; icon?: React.ReactNode }[] = [];
  if (!run && !detail.evaluation_source_id)
    items.push({ key: 'edit', label: '编辑任务', icon: <Pencil size={14} /> });
  if (
    !run &&
    !detail.evaluation_source_id &&
    !['done', 'closed'].includes(task.status)
  )
    items.push({
      key: 'ask',
      label: '发起请求',
      icon: <MessageSquareText size={14} />,
    });
  for (const action of actions) {
    if (action !== primary && (!detail.plan?.assignee_id || mine))
      items.push({ key: action, label: titles[action] });
  }
  function choose(action: Action) {
    mutation.reset();
    setDialog({ action, task, run });
  }
  const active = dialog?.action;
  function submit(values: ActionFormValues) {
    if (!dialog) return;
    const { id, version } = dialog.task;
    mutation.mutate(async () => {
      if (active === 'queue')
        return api.queue(id, {
          agent: values.agent,
          expected_version: version,
          retries: values.retries,
        });
      if (active === 'cancel') {
        if (!dialog.run || dialog.run.id !== run?.id)
          throw new Error('执行轮次已变更，请关闭窗口并核对最新记录。');
        return api.cancel(dialog.run.id, { reason: values.reason });
      }
      if (active === 'ask')
        return api.ask(id, {
          recipient_id: values.recipient_id,
          kind: values.kind,
          title: values.title,
          body: values.body,
          blocking: values.kind === 'fyi' ? false : values.blocking,
          options: values.options,
        });
      if (!active || active === 'edit') throw new Error('请选择操作');
      return api.transition(id, {
        expected_version: version,
        action: active,
        note: values.note,
        next_step: values.next_step,
        outcome: values.outcome,
        reviewer_id: values.reviewer_id,
        closed_reason: values.closed_reason,
        waiting_reason: values.waiting_reason,
        parked_until: values.until
          ? new Date(values.until).toISOString()
          : undefined,
      });
    });
  }
  return (
    <>
      {primary && (
        <Button
          type={
            primary === 'queue' || primary === 'complete'
              ? 'primary'
              : 'default'
          }
          danger={primary === 'cancel'}
          icon={
            primary === 'queue' ? (
              <Bot size={17} />
            ) : primary === 'cancel' ? (
              <Square size={13} />
            ) : undefined
          }
          onClick={() => choose(primary)}
        >
          {titles[primary]}
        </Button>
      )}
      {items.length > 0 && (
        <Dropdown
          trigger={['click']}
          menu={{ items, onClick: ({ key }) => choose(key as Action) }}
        >
          <Button icon={<Ellipsis size={18} />} aria-label="更多任务操作" />
        </Dropdown>
      )}
      {active === 'edit' && dialog && (
        <TaskForm
          task={dialog.task}
          close={() => setDialog(undefined)}
          saved={() => setDialog(undefined)}
        />
      )}
      {active && active !== 'edit' && (
        <Modal
          open
          title={titles[active]}
          footer={null}
          onCancel={() => setDialog(undefined)}
          width={490}
          destroyOnHidden
        >
          <Form
            name="taskAction"
            form={form}
            className={s.form}
            layout="vertical"
            requiredMark={false}
            preserve={false}
            initialValues={{
              agent: detail.plan?.agents[0] ?? 'codex',
              retries: 1,
              kind: 'decision',
              blocking: true,
              reviewer_id: task.reviewer_id,
              recipient_id: task.reviewer_id ?? task.created_by,
            }}
            onFinish={submit}
          >
            {active === 'queue' ? (
              <>
                <p className={s.note}>
                  由你在本机启动的同名执行端领取。执行端失联时，新会话可以从最近的进度继续。
                </p>
                {detail.plan && !detail.plan.assignee_id ? (
                  <Form.Item
                    label="执行端名称"
                    name="agent"
                    rules={[{ required: true }]}
                  >
                    <Select
                      options={detail.plan.agents.map((value) => ({
                        value,
                        label: value,
                      }))}
                    />
                  </Form.Item>
                ) : (
                  <ExecutorField />
                )}
                <Form.Item
                  label="允许自动恢复的次数"
                  name="retries"
                  rules={[{ required: true }]}
                >
                  <InputNumber precision={0} min={0} max={5} />
                </Form.Item>
              </>
            ) : active === 'cancel' ? (
              <>
                <p className={s.note}>
                  取消第 {dialog.run?.attempt} 次执行 · {dialog.run?.agent}
                </p>
                <Form.Item
                  label="取消原因"
                  name="reason"
                  rules={[{ required: true, whitespace: true }]}
                >
                  <Input.TextArea maxLength={2000} />
                </Form.Item>
              </>
            ) : active === 'ask' ? (
              <>
                <div className={s.pair}>
                  <Form.Item label="类型" name="kind">
                    <Select options={options(kindText)} />
                  </Form.Item>
                  <Form.Item
                    label="接收人"
                    name="recipient_id"
                    rules={[{ required: true }]}
                  >
                    <Select options={people} />
                  </Form.Item>
                </div>
                <Form.Item
                  label="请求标题"
                  name="title"
                  rules={[{ required: true, whitespace: true }]}
                >
                  <Input maxLength={200} />
                </Form.Item>
                <Form.Item
                  label="请求内容"
                  name="body"
                  rules={[{ required: true, whitespace: true }]}
                >
                  <Input.TextArea rows={3} maxLength={4000} />
                </Form.Item>
                {(requestKind === 'decision' || requestKind === 'question') && (
                  <Form.Item label="可选答复" name="options">
                    <Select
                      mode="tags"
                      maxCount={10}
                      tokenSeparators={['，', ',']}
                      placeholder="输入后按回车，接收人也能自己填写"
                    />
                  </Form.Item>
                )}
                {requestKind !== 'fyi' && (
                  <Form.Item
                    label="收到答复后再继续"
                    name="blocking"
                    valuePropName="checked"
                  >
                    <Switch />
                  </Form.Item>
                )}
              </>
            ) : (
              <>
                {active === 'submit_review' && (
                  <Form.Item
                    label="评审人"
                    name="reviewer_id"
                    rules={[{ required: true }]}
                  >
                    <Select
                      options={people}
                      suffixIcon={<UserRound size={15} />}
                    />
                  </Form.Item>
                )}
                {active === 'complete' && (
                  <Form.Item
                    label="完成结果与验收依据"
                    name="outcome"
                    rules={[{ required: true, whitespace: true }]}
                  >
                    <Input.TextArea rows={3} maxLength={50000} />
                  </Form.Item>
                )}
                {active === 'close' && (
                  <Form.Item
                    label="关闭原因"
                    name="closed_reason"
                    rules={[{ required: true, whitespace: true }]}
                  >
                    <Input.TextArea maxLength={2000} />
                  </Form.Item>
                )}
                {(active === 'park' || active === 'wait') && (
                  <Form.Item
                    label="等待原因"
                    name="waiting_reason"
                    rules={[{ required: active === 'wait', whitespace: true }]}
                  >
                    <Input maxLength={2000} />
                  </Form.Item>
                )}
                {active === 'park' && (
                  <Form.Item label="自动恢复时间" name="until">
                    <Input type="datetime-local" />
                  </Form.Item>
                )}
                {['start', 'progress', 'reopen', 'submit_review'].includes(
                  active,
                ) && (
                  <Form.Item label="下一步" name="next_step">
                    <Input maxLength={2000} placeholder={task.next_step} />
                  </Form.Item>
                )}
                <Form.Item
                  name="note"
                  label={active === 'submit_review' ? '评审说明' : '补充说明'}
                >
                  <Input.TextArea rows={3} maxLength={4000} />
                </Form.Item>
              </>
            )}
            <Hint error={mutation.error} />
            <footer className={s.footer}>
              <Button onClick={() => setDialog(undefined)}>取消</Button>
              <Button
                type="primary"
                danger={active === 'cancel' || active === 'close'}
                htmlType="submit"
                loading={mutation.isPending}
              >
                {active === 'queue'
                  ? '确认分派'
                  : active === 'ask'
                    ? '发送请求'
                    : `确认${titles[active]}`}
              </Button>
            </footer>
          </Form>
        </Modal>
      )}
    </>
  );
}
