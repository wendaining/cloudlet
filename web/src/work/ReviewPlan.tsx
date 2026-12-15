import { useState } from 'react';
import { Button, Form, Input, InputNumber, Modal, Popconfirm } from 'antd';
import { CalendarClock } from 'lucide-react';
import { Link } from 'react-router';
import type { Goal, Task } from './api';
import { useWorkspace, useChange } from './hooks';
import { date, statusText } from './labels';
import { Hint } from './Shared';
import s from './pages.module.css';
import f from './forms.module.css';

type Values = { agent: string; minutes: number; first?: string };
export function ReviewPlan({ goal, tasks }: { goal: Goal; tasks: Task[] }) {
  const { api, session, project, canWrite } = useWorkspace();
  const [editing, setEditing] = useState<number>();
  const save = useChange(() => setEditing(undefined));
  const canPlan =
    canWrite && goal.owner_id === session.user.id && goal.status === 'active';
  const plan = goal.review_plan;
  const last = tasks.find((t) => t.id === goal.review_last_task_id);
  if (!canPlan && !plan && !last) return null;
  const submit = ({ agent, minutes, first }: Values) => {
    if (!editing) return;
    save.mutate(() =>
      api.editGoal(goal.id, {
        expected_version: editing,
        review_plan: {
          agent,
          minutes,
          next_at: first ? new Date(first).toISOString() : undefined,
        },
      }),
    );
  };
  return (
    <section className={s.schedule}>
      <h3>
        <CalendarClock size={18} />
        定期复查
      </h3>
      {plan?.next_at ? (
        <p>
          {plan.agent} 每 {plan.minutes} 分钟检查一次，下一次计划在{' '}
          {date(plan.next_at)}。未完成的复查会阻止重复分派。
        </p>
      ) : (
        <p>复查计划未启用。</p>
      )}
      {last && (
        <Link
          className={s.reference}
          to={`/projects/${project.id}/tasks/${last.id}`}
        >
          第 {goal.review_count} 次复查 / #{last.number}{' '}
          {statusText[last.status]}
        </Link>
      )}
      {canPlan && (
        <div className={s.buttons}>
          <Button
            disabled={!goal.outcome}
            onClick={() => {
              save.reset();
              setEditing(goal.version);
            }}
          >
            {plan ? '调整计划' : '安排复查'}
          </Button>
          {!goal.outcome && <span>先在目标中填写验收标准。</span>}
          {plan && (
            <Popconfirm
              title="停止创建后续复查任务？"
              description="已经创建的任务会保留。"
              onConfirm={() =>
                save.mutate(() =>
                  api.editGoal(goal.id, {
                    expected_version: goal.version,
                    stop_reviews: true,
                  }),
                )
              }
            >
              <Button type="text" loading={save.isPending}>
                停止复查
              </Button>
            </Popconfirm>
          )}
        </div>
      )}
      {!editing && <Hint error={save.error} />}
      {editing && (
        <Modal
          title="安排复查"
          footer={null}
          open
          onCancel={() => setEditing(undefined)}
        >
          <Form<Values>
            name="recurrence"
            layout="vertical"
            className={f.form}
            initialValues={{
              agent: plan?.agent ?? 'codex',
              minutes: plan?.minutes ?? 1440,
            }}
            onFinish={submit}
            requiredMark={false}
          >
            <p className={f.note}>
              到期时自动创建一项关联任务，由你在本机启动的同名执行端领取。暂停目标或更换负责人会停止计划。
            </p>
            <Form.Item
              label="执行端名称"
              name="agent"
              rules={[{ required: true, whitespace: true }]}
            >
              <Input maxLength={64} />
            </Form.Item>
            <Form.Item
              label="复查间隔（分钟）"
              name="minutes"
              rules={[{ required: true }]}
            >
              <InputNumber
                min={1}
                max={525600}
                precision={0}
                style={{ width: '100%' }}
              />
            </Form.Item>
            <Form.Item
              label="首次复查时间"
              name="first"
              extra="留空时立即安排一次复查。"
            >
              <Input type="datetime-local" />
            </Form.Item>
            <Hint error={save.error} />
            <div className={f.footer}>
              <Button onClick={() => setEditing(undefined)}>取消</Button>
              <Button type="primary" htmlType="submit" loading={save.isPending}>
                保存计划
              </Button>
            </div>
          </Form>
        </Modal>
      )}
    </section>
  );
}
