import { useState } from 'react';
import { Eye, EyeOff } from 'lucide-react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Brand, Flight } from './Brand';
import { login } from './client';
import styles from './login.module.css';

export function Login() {
  const cache = useQueryClient();
  const [reveal, setReveal] = useState(false);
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
          <form
            method="post"
            onSubmit={(event) => {
              event.preventDefault();
              const data = new FormData(event.currentTarget);
              auth.mutate({
                email: String(data.get('email')),
                password: String(data.get('password')),
              });
            }}
          >
            <label htmlFor="email">邮箱</label>
            <input
              id="email"
              name="email"
              autoComplete="username"
              placeholder="项目账号邮箱"
              type="email"
              required
              onInvalid={(event) =>
                event.currentTarget.setCustomValidity('请输入有效邮箱')
              }
              onInput={(event) => event.currentTarget.setCustomValidity('')}
            />
            <label htmlFor="password">密码</label>
            <div className={styles.password}>
              <input
                id="password"
                name="password"
                type={reveal ? 'text' : 'password'}
                autoComplete="current-password"
                placeholder="输入登录密码"
                spellCheck={false}
                autoCapitalize="none"
                autoCorrect="off"
                required
                onInvalid={(event) =>
                  event.currentTarget.setCustomValidity('请输入密码')
                }
                onInput={(event) => event.currentTarget.setCustomValidity('')}
              />
              <button
                type="button"
                aria-label={reveal ? '隐藏密码' : '显示密码'}
                aria-controls="password"
                onClick={() => setReveal(!reveal)}
              >
                {reveal ? <Eye size={17} /> : <EyeOff size={17} />}
              </button>
            </div>
            {auth.error && <p role="alert">{auth.error.message}</p>}
            <button
              type="submit"
              className={styles.primary}
              disabled={auth.isPending}
            >
              {auth.isPending ? '正在登录…' : '登录'}
            </button>
          </form>
        </div>
      </section>
    </main>
  );
}
