import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Button, Form, Input, Modal, Popconfirm, Progress, Select } from 'antd';
import { Plus, Target, X } from 'lucide-react';
import { Link, useNavigate, useParams } from 'react-router';
import type { Goal, Schema } from './api';
import { date, goalText, options, reviewText } from './labels';
import { useChange, useTasks, useWorkspace } from './hooks';
import { EmptyState, Hint, Loading, Status, Tags } from './Shared';
import { ReviewPlan } from './ReviewPlan';
import s from './pages.module.css';
import f from './forms.module.css';

function GoalForm({
  goal,
  saved,
  close,
}: {
  goal?: Goal;
  saved: (g: Goal) => void;
  close: () => void;
}) {
  const { api, members, session } = useWorkspace();
  const change = useChange<Goal>(saved);
  type Values = Schema['CreateWorkGoalRequest'] & { status?: Goal['status'] };
  return (
    <Modal
      open
      title={goal ? '编辑目标' : '新建目标'}
      footer={null}
      onCancel={close}
    >
      <Form<Values>
        className={f.form}
        layout="vertical"
        initialValues={{
          title: goal?.title,
          description: goal?.description,
          outcome: goal?.outcome,
          owner_id: goal?.owner_id ?? session.user.id,
          status: goal?.status,
          tags: goal?.tags,
        }}
        requiredMark={false}
        onFinish={(v) =>
          change.mutate(() =>
            goal
              ? api.editGoal(goal.id, { ...v, expected_version: goal.version })
              : api.createGoal(v),
          )
        }
      >
        <Form.Item
          name="title"
          label="目标名称"
          rules={[{ required: true, whitespace: true }]}
        >
          <Input maxLength={200} autoFocus />
        </Form.Item>
        <Form.Item name="description" label="说明">
          <Input.TextArea rows={3} maxLength={50000} />
        </Form.Item>
        <Form.Item name="outcome" label="验收标准">
          <Input.TextArea
            maxLength={50000}
            placeholder="如何判断目标已经达成？"
          />
        </Form.Item>
        <div className={f.pair}>
          <Form.Item name="owner_id" label="负责人">
            <Select
              options={members.map((m) => ({
                label: m.email,
                value: m.user_id,
              }))}
            />
          </Form.Item>
          {goal && (
            <Form.Item name="status" label="目标状态">
              <Select options={options(goalText)} />
            </Form.Item>
          )}
          <Form.Item name="tags" label="标签">
            <Select mode="tags" maxCount={20} placeholder="回车添加标签" />
          </Form.Item>
        </div>
        <Hint error={change.error} />
        <div className={f.footer}>
          <Button onClick={close}>取消</Button>
          <Button type="primary" loading={change.isPending} htmlType="submit">
            {goal ? '保存修改' : '创建目标'}
          </Button>
        </div>
      </Form>
    </Modal>
  );
}

function GoalView({ id, edit }: { id: string; edit: (goal: Goal) => void }) {
  const { project, session, api, canWrite, members } = useWorkspace();
  const [review, setReview] = useState(false);
  const [q, setQ] = useState('');
  const change = useChange(() => setReview(false));
  const data = useQuery({
    queryKey: ['work', session.user.id, project.id, 'goal', id],
    queryFn: () => api.goal(id),
    refetchInterval: (q) => (q.state.data?.goal.review_plan ? 3000 : 9000),
  });
  const tasks = useTasks({ q: q || undefined });
  if (data.error) return <Hint error={data.error} />;
  if (!data.data) return <Loading />;
  const { goal, tasks: linked, reviews } = data.data;
  const owner = members.find((m) => m.user_id === goal.owner_id);
  const choices = tasks.data?.pages
    .flatMap((p) => p.tasks)
    .filter((t) => !linked.some((other) => other.id === t.id))
    .map((t) => ({ label: `#${t.number} ${t.title}`, value: t.id }));
  return (
    <article className={s.entry}>
      <Link className={s.mobileBack} to={`/projects/${project.id}/goals`}>
        返回目标列表
      </Link>
      <div className={s.heading}>
        <h2>{goal.title}</h2>
        {canWrite &&
          (!goal.review_plan || goal.owner_id === session.user.id) && (
            <Button onClick={() => edit(goal)}>编辑目标</Button>
          )}
      </div>
      <div className={s.entryMeta}>
        <span>
          {owner?.email ?? '待指定负责人'} / {goalText[goal.status]}
        </span>
        {goal.due_at && <time>截止 {date(goal.due_at)}</time>}
      </div>
      <Tags tags={goal.tags} />
      {!goal.owner_id && goal.review_count > 0 && (
        <p className={s.prose}>
          复查计划已停用。编辑目标并指定负责人后，由新负责人安排下一次复查。
        </p>
      )}
      <p className={s.prose}>{goal.description}</p>
      {goal.outcome && (
        <>
          <h3>验收标准</h3>
          <p className={s.prose}>{goal.outcome}</p>
        </>
      )}
      <ReviewPlan goal={goal} tasks={linked} />
      <h3>
        关联任务
        <span>
          {goal.completed_task_count} / {goal.task_count} 已完成
        </span>
      </h3>
      {goal.task_count > 0 && (
        <Progress
          percent={Math.round(
            (100 * goal.completed_task_count) / goal.task_count,
          )}
          size="small"
          strokeColor="var(--blue)"
        />
      )}
      {linked.map((t) => (
        <div key={t.id} className={s.goalTask}>
          <Status status={t.status} iconOnly />
          <Link to={`/projects/${project.id}/tasks/${t.id}`}>
            #{t.number} {t.title}
          </Link>
          {canWrite && !data.data.review_task_ids.includes(t.id) && (
            <Popconfirm
              title="移除任务关联？"
              onConfirm={() => change.mutate(() => api.unlink(id, t.id))}
            >
              <Button
                type="text"
                size="small"
                aria-label="移除任务关联"
                icon={<X size={15} />}
              />
            </Popconfirm>
          )}
        </div>
      ))}
      {canWrite && (
        <Select<string>
          style={{ width: '100%', marginTop: 12 }}
          aria-label="关联已有任务"
          placeholder="搜索并关联任务"
          options={choices}
          value={undefined}
          loading={tasks.isPending || change.isPending}
          onChange={(task_id) => change.mutate(() => api.link(id, { task_id }))}
          showSearch={{ filterOption: false, onSearch: setQ }}
        />
      )}
      <Hint error={tasks.error ?? (!review ? change.error : null)} />
      <h3>
        目标评审<span>{reviews.length}</span>
        {canWrite && (
          <Button
            size="small"
            type="link"
            onClick={() => {
              change.reset();
              setReview(true);
            }}
          >
            记录评审
          </Button>
        )}
      </h3>
      {reviews.map((r) => (
        <div key={r.id} className={s.review}>
          <div className={s.reviewLine}>
            <b>{reviewText[r.assessment]}</b>
            <time>{date(r.created_at)}</time>
          </div>
          <p>{r.summary}</p>
          {r.next_action && <p>下一步：{r.next_action}</p>}
        </div>
      ))}
      {!reviews.length && <p>评审可以记录达成目标的证据和下一步。</p>}
      {review && (
        <Modal
          title="记录目标评审"
          open
          footer={null}
          onCancel={() => setReview(false)}
        >
          <Form<Schema['CreateWorkGoalReviewRequest']>
            layout="vertical"
            requiredMark={false}
            className={f.form}
            initialValues={{ assessment: 'on_track' }}
            onFinish={(body) => change.mutate(() => api.review(id, body))}
          >
            <Form.Item label="进展判断" name="assessment">
              <Select options={options(reviewText)} />
            </Form.Item>
            <Form.Item
              name="summary"
              label="评审依据"
              rules={[{ required: true, whitespace: true }]}
            >
              <Input.TextArea rows={4} maxLength={2000} />
            </Form.Item>
            <Form.Item name="next_action" label="下一步">
              <Input maxLength={2000} />
            </Form.Item>
            <Hint error={change.error} />
            <Button type="primary" loading={change.isPending} htmlType="submit">
              保存评审
            </Button>
          </Form>
        </Modal>
      )}
    </article>
  );
}

export default function Goals() {
  const { project, session, api, canWrite } = useWorkspace();
  const { goalID } = useParams();
  const navigate = useNavigate();
  const root = `/projects/${project.id}/goals`;
  const [form, setForm] = useState<Goal | 'new'>();
  const list = useQuery({
    queryKey: ['work', session.user.id, project.id, 'goals'],
    queryFn: () => api.goals(),
    refetchInterval: 9000,
  });
  const selected = goalID ?? list.data?.[0]?.id;
  return (
    <main className={s.page}>
      <div className={s.heading}>
        <h2>项目目标</h2>
        {canWrite && (
          <Button
            type="primary"
            icon={<Plus size={16} />}
            onClick={() => setForm('new')}
          >
            新建目标
          </Button>
        )}
      </div>
      <Hint error={list.error} />
      {list.isPending ? (
        <Loading />
      ) : selected ? (
        <div className={s.columns} data-open={!!goalID}>
          <aside>
            {list.data?.map((g) => (
              <Link
                to={root + '/' + g.id}
                key={g.id}
                className={s.block}
                aria-current={selected === g.id ? 'page' : undefined}
              >
                <strong>{g.title}</strong>
                <span>
                  {goalText[g.status]}
                  <span>
                    {g.completed_task_count} / {g.task_count} 项
                  </span>
                </span>
              </Link>
            ))}
          </aside>
          <GoalView key={selected} id={selected} edit={setForm} />
        </div>
      ) : (
        !list.error && (
          <EmptyState
            icon={<Target size={26} />}
            title="定义一个可检查的目标"
            body="关联多项任务，记录验收标准，在评审中确认实际结果。"
          />
        )
      )}
      {form && (
        <GoalForm
          goal={form === 'new' ? undefined : form}
          close={() => setForm(undefined)}
          saved={(g) => {
            setForm(undefined);
            navigate(root + '/' + g.id);
          }}
        />
      )}
    </main>
  );
}
