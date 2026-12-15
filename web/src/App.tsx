import { lazy, Suspense } from 'react';
import { Alert, Button, Result, Spin } from 'antd';
import { useQuery } from '@tanstack/react-query';
import { Navigate, Route, Routes } from 'react-router';
import { session, type Session } from './client';
import { Login } from './Login';
import { Shell } from './Shell';
import { lastProject } from './work/hooks';
import { taskEntryPath, taskSessionKey } from './work/taskSession';
import { Projects } from './Projects';
import styles from './app.module.css';

const Board = lazy(() => import('./work/Board'));
const Inbox = lazy(() => import('./work/Inbox'));
const Goals = lazy(() => import('./work/Goals'));
const Knowledge = lazy(() => import('./work/Knowledge'));
const Runs = lazy(() => import('./work/Runs'));
const Evolution = lazy(() => import('./evolution/EvolutionPage'));
const Tools = lazy(() => import('./ProjectDetail'));

function Connecting() {
  return (
    <div className={styles.loading}>
      <Spin size="large" aria-label="正在载入" />
    </div>
  );
}

function Home({ account }: { account: Session }) {
  const project = lastProject(account);
  if (!project) return <Navigate replace to="/projects" />;
  const key = taskSessionKey(account.user.id, project.id);
  return (
    <Navigate
      replace
      to={taskEntryPath(project.id, sessionStorage.getItem(key))}
    />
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
      <main className={styles.login}>
        <Alert
          type="error"
          title={account.error.message}
          action={
            <Button onClick={() => void account.refetch()}>重新连接</Button>
          }
        />
      </main>
    );
  if (!account.data) return <Login />;
  const current = account.data;
  const shell = <Shell key={current.user.id} session={current} />;
  return (
    <Suspense fallback={<Connecting />}>
      <Routes>
        <Route path="/" element={<Home account={current} />} />
        <Route element={shell}>
          <Route path="/projects" element={<Projects />} />
          <Route path="/inbox" element={<Inbox />} />
        </Route>
        <Route path="/projects/:projectID" element={shell}>
          <Route index element={<Board />} />
          <Route path="tasks/:taskID?" element={<Board />} />
          <Route path="runs" element={<Runs />} />
          <Route path="evolution" element={<Evolution />} />
          <Route path="goals/:goalID?" element={<Goals />} />
          <Route path="knowledge/:entryID?" element={<Knowledge />} />
          <Route path="tools/:section?" element={<Tools />} />
        </Route>
        <Route
          path="*"
          element={
            <Result
              status="404"
              title="页面不存在"
              extra={<a href="/">返回工作台</a>}
            />
          }
        />
      </Routes>
    </Suspense>
  );
}
