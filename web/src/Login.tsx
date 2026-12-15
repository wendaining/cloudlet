import { Alert, Button, Form, Input } from 'antd';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Brand, Flight } from './Brand';
import { login, type LoginRequest } from './client';
import styles from './login.module.css';

export function Login() {
  const cache = useQueryClient();
  const auth = useMutation({
    mutationFn: login,
    onSuccess: (account) => {
      // An expired session can leave the previous user's project data in memory.
      cache.removeQueries({ predicate: (q) => q.queryKey[0] !== 'session' });
      cache.setQueryData(['session'], account);
    },
  });
  return (
    <main className={styles.screen}>
      <div className={styles.mural}>
        <div className={styles.legend}>
          <Brand />
          <h2>从上次进度继续</h2>
          <p>在同一项任务里，查看 Agent 做过的工作、回答问题、核对交付结果。</p>
        </div>
        <Flight />
      </div>
      <section className={styles.access}>
        <div className={styles.form}>
          <div className={styles.mobileBrand}>
            <Brand />
          </div>
          <h1>登录工作台</h1>
          <Form<LoginRequest>
            layout="vertical"
            size="large"
            onFinish={(values) => auth.mutate(values)}
            requiredMark={false}
          >
            <Form.Item
              name="email"
              label="邮箱"
              rules={[
                { required: true, type: 'email', message: '请输入有效邮箱' },
              ]}
            >
              <Input
                autoComplete="username"
                placeholder="项目账号邮箱"
                type="email"
              />
            </Form.Item>
            <Form.Item
              name="password"
              label="密码"
              rules={[{ required: true, message: '请输入密码' }]}
            >
              <Input.Password
                autoComplete="current-password"
                placeholder="输入登录密码"
              />
            </Form.Item>
            {auth.error && (
              <Alert role="alert" type="error" title={auth.error.message} />
            )}
            <Button
              type="primary"
              htmlType="submit"
              aria-label="登录"
              block
              loading={auth.isPending}
            >
              登录
            </Button>
          </Form>
        </div>
      </section>
    </main>
  );
}
