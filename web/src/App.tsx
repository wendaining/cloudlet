import { lazy, Suspense } from 'react';
import { useQuery } from '@tanstack/react-query';
import { session } from './client';
import { Login } from './Login';
import styles from './login.module.css';

const Workspace = lazy(() => import('./Workspace'));

function Connecting() {
  return (
    <div role="status" className={styles.loading}>
      正在载入工作台…
    </div>
  );
}

export function App() {
  const account = useQuery({
    queryKey: ['session'],
    queryFn: session,
    refetchInterval: 30000,
    refetchOnWindowFocus: true,
  });
  if (account.isPending) return <Connecting />;
  if (account.error)
    return (
      <main className={styles.loading}>
        <p role="alert">{account.error.message}</p>
        <button
          className={styles.primary}
          onClick={() => void account.refetch()}
        >
          重新连接
        </button>
      </main>
    );
  if (!account.data) return <Login />;
  return (
    <Suspense fallback={<Connecting />}>
      <Workspace account={account.data} />
    </Suspense>
  );
}
