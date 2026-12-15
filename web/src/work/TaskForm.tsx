import { Button, Form, Input, Modal, Select, Space } from 'antd';
import { useState } from 'react';
import type { Task } from './api';
import { options, priorityText } from './labels';
import { useChange, useWorkspace } from './hooks';
import { Hint } from './Shared';
import s from './forms.module.css';

type Values = {
  title: string;
  description?: string;
  next_step?: string;
  owner_id?: string;
  reviewer_id?: string;
  tags?: string[];
  priority: Task['priority'];
  due?: string;
  eta?: string;
};
function localDate(value?: string) {
  if (!value) return '';
  const date = new Date(value);
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000)
    .toISOString()
    .slice(0, 16);
}
export function TaskForm({
  task,
  close,
  saved,
}: {
  task?: Task;
  close: () => void;
  saved: (task: Task) => void;
}) {
  const { api, members, session } = useWorkspace();
  const save = useChange<Task>(saved);
  const [advanced, setAdvanced] = useState(!!task);
  const people = members.map((m) => ({
    label: m.email + (m.user_id === session.user.id ? '（我）' : ''),
    value: m.user_id,
  }));
  const initial: Values = {
    title: task?.title ?? '',
    description: task?.description,
    next_step: task?.next_step,
    priority: task?.priority ?? 'normal',
    tags: task?.tags,
    owner_id: task ? task.owner_id : session.user.id,
    reviewer_id: task?.reviewer_id,
    due: localDate(task?.due_at),
    eta: localDate(task?.eta_at),
  };
  function submit({ due, eta, ...fields }: Values) {
    const body = {
      ...fields,
      due_at: due ? new Date(due).toISOString() : undefined,
      eta_at: eta ? new Date(eta).toISOString() : undefined,
    };
    save.mutate(() =>
      task
        ? api.edit(task.id, {
            ...body,
            expected_version: task.version,
            clear_owner: !fields.owner_id,
            clear_reviewer: !fields.reviewer_id,
            clear_due_at: !due,
            clear_eta_at: !eta,
          })
        : api.create(body),
    );
  }
  return (
    <Modal
      title={task ? '编辑任务' : '新建任务'}
      open
      onCancel={close}
      footer={null}
      width={590}
      destroyOnHidden
    >
      <Form<Values>
        layout="vertical"
        requiredMark={false}
        initialValues={initial}
        onFinish={submit}
        className={s.form}
      >
        <Form.Item
          name="title"
          label="任务名称"
          rules={[
            { required: true, whitespace: true, message: '填写任务名称' },
          ]}
        >
          <Input autoFocus maxLength={200} placeholder="要完成什么工作？" />
        </Form.Item>
        <Form.Item name="description" label="要求与验收条件">
          <Input.TextArea
            autoSize={{ minRows: 3, maxRows: 9 }}
            maxLength={50000}
            placeholder="写明交付物，以及如何判断它符合要求。"
          />
        </Form.Item>
        <Form.Item name="next_step" label="下一步">
          <Input maxLength={2000} placeholder="下一次会话从哪里继续？" />
        </Form.Item>
        <div className={s.pair}>
          <Form.Item label="负责人" name="owner_id">
            <Select allowClear placeholder="尚未指派" options={people} />
          </Form.Item>
          <Form.Item label="优先级" name="priority">
            <Select options={options(priorityText)} />
          </Form.Item>
        </div>
        {!advanced && (
          <Button
            type="link"
            className={s.more}
            onClick={() => setAdvanced(true)}
          >
            添加标签、评审人与时间
          </Button>
        )}
        {advanced && (
          <>
            <div className={s.pair}>
              <Form.Item label="标签" name="tags">
                <Select
                  mode="tags"
                  maxCount={20}
                  tokenSeparators={['，', ',']}
                  placeholder="输入标签后按回车"
                />
              </Form.Item>
              <Form.Item label="评审人" name="reviewer_id">
                <Select
                  options={people}
                  allowClear
                  placeholder="选择项目成员"
                />
              </Form.Item>
              <Form.Item label="截止时间" name="due">
                <Input type="datetime-local" />
              </Form.Item>
              <Form.Item label="预计完成" name="eta">
                <Input type="datetime-local" />
              </Form.Item>
            </div>
          </>
        )}
        <Hint error={save.error} />
        <footer className={s.footer}>
          <Space>
            <Button onClick={close}>取消</Button>
            <Button type="primary" htmlType="submit" loading={save.isPending}>
              {task ? '保存修改' : '创建任务'}
            </Button>
          </Space>
        </footer>
      </Form>
    </Modal>
  );
}
