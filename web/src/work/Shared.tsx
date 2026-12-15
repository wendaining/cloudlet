import { useState, type ReactNode } from 'react';
import { Alert, Button, Form, Input, Spin } from 'antd';
import {
  ArrowUp,
  Check,
  Circle,
  CircleDashed,
  Clock3,
  MessageSquareText,
  Minus,
  Pause,
  X,
} from 'lucide-react';
import { type Request, type Task } from './api';
import { date, kindText, statusText } from './labels';
import { useChange } from './hooks';
import { boardAPI } from './api';
import s from './shared.module.css';

const icons = {
  ready: CircleDashed,
  in_progress: Circle,
  waiting: Clock3,
  human_review: MessageSquareText,
  parked: Pause,
  done: Check,
  closed: X,
};

export function Status({
  status,
  iconOnly = false,
}: {
  status: Task['status'];
  iconOnly?: boolean;
}) {
  const Icon = icons[status];
  return (
    <span className={s.status} data-state={status} title={statusText[status]}>
      <span>
        <Icon size={14} strokeWidth={status === 'done' ? 3 : 2} />
      </span>
      {!iconOnly && statusText[status]}
    </span>
  );
}

export function Hint({ error }: { error: Error | null | undefined }) {
  return error ? (
    <Alert
      type="error"
      role="alert"
      title={error.message}
      className={s.error}
    />
  ) : null;
}

export function EmptyState({
  title,
  body,
  children,
  icon,
}: {
  title: string;
  body?: string;
  children?: ReactNode;
  icon?: ReactNode;
}) {
  return (
    <div className={s.empty}>
      {icon && <span>{icon}</span>}
      <h3>{title}</h3>
      {body && <p>{body}</p>}
      {children}
    </div>
  );
}

export function Loading() {
  return (
    <div className={s.loader}>
      <Spin />
    </div>
  );
}

export function Priority({ task }: { task: Task }) {
  if (task.priority === 'normal') return null;
  return task.priority === 'high' ? (
    <span className={s.high}>
      <ArrowUp size={14} />
      高优先级
    </span>
  ) : (
    <span className={s.low}>
      <Minus size={14} />
      低优先级
    </span>
  );
}

export function Tags({ tags }: { tags: string[] }) {
  return tags.length ? (
    <div className={s.tags}>
      {tags.map((tag) => (
        <span key={tag}>{tag}</span>
      ))}
    </div>
  ) : null;
}

export function Decision({
  request,
  userID,
  manage = false,
}: {
  request: Request;
  userID: string;
  manage?: boolean;
}) {
  const [form] = Form.useForm<{ answer: string }>();
  const { mutate, error, isPending } = useChange();
  const api = boardAPI(request.project_id);
  const open = request.status === 'open';
  const [withdrawing, setWithdrawing] = useState(false);
  const recipient = request.recipient_id === userID;
  const answer = open && recipient && !withdrawing;
  const withdraw = open && (manage || request.requester_id === userID);
  return (
    <div className={s.request} data-open={open}>
      <div className={s.requestHead}>
        <MessageSquareText size={15} />
        <b>{kindText[request.kind]}</b>
        {request.blocking && open
          ? '答复后继续'
          : open
            ? '等待答复'
            : request.status === 'answered'
              ? '已答复'
              : '已撤回'}
        <time>{date(request.created_at)}</time>
      </div>
      <h4>{request.title}</h4>
      {request.title !== request.body && <p>{request.body}</p>}
      {!open && (
        <div className={s.reply}>
          <Check size={16} />
          <p>{request.answer}</p>
        </div>
      )}
      {(answer || withdraw) && (
        <Form
          name={`request-${request.id}`}
          form={form}
          onFinish={(v) =>
            mutate(() =>
              answer
                ? api.answer(request.id, v)
                : api.withdraw(request.id, { reason: v.answer }),
            )
          }
        >
          {answer && request.options.length > 0 && (
            <div className={s.choices}>
              {request.options.map((option) => (
                <Button
                  key={option}
                  onClick={() => form.setFieldValue('answer', option)}
                >
                  {option}
                </Button>
              ))}
            </div>
          )}
          <Form.Item
            name="answer"
            rules={[
              {
                required: true,
                whitespace: true,
                message: answer ? '请填写答复' : '请填写撤回原因',
              },
            ]}
          >
            <Input.TextArea
              autoSize={{ minRows: 2, maxRows: 6 }}
              placeholder={answer ? '写下你的答复' : '填写撤回原因'}
              aria-label={answer ? '答复内容' : '撤回原因'}
              maxLength={4000}
            />
          </Form.Item>
          <div className={s.row}>
            <Button
              type={answer ? 'primary' : 'default'}
              htmlType="submit"
              loading={isPending}
            >
              {answer ? '提交答复' : '撤回请求'}
            </Button>
            {recipient && withdraw && (
              <Button
                type="text"
                disabled={isPending}
                onClick={() => {
                  form.resetFields();
                  setWithdrawing(!withdrawing);
                }}
              >
                {withdrawing ? '返回答复' : '撤回请求'}
              </Button>
            )}
          </div>
        </Form>
      )}
      <Hint error={error} />
    </div>
  );
}
