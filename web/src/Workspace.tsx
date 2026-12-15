import { lazy } from 'react';
import { ConfigProvider } from 'antd';
import zhCN from 'antd/locale/zh_CN';
import { BrowserRouter, Navigate, Route, Routes } from 'react-router';
import type { Session } from './client';
import { Shell } from './Shell';
import { lastProject } from './work/hooks';
import { taskEntryPath, taskSessionKey } from './work/taskSession';

const Result = lazy(() => import('antd/es/result'));
const Projects = lazy(() => import('./Projects'));
const Board = lazy(() => import('./work/Board'));
const Inbox = lazy(() => import('./work/Inbox'));
const Goals = lazy(() => import('./work/Goals'));
const Knowledge = lazy(() => import('./work/Knowledge'));
const Runs = lazy(() => import('./work/Runs'));
const Evolution = lazy(() => import('./evolution/EvolutionPage'));
const Tools = lazy(() => import('./ProjectDetail'));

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

export default function Workspace({ account }: { account: Session }) {
  const shell = <Shell key={account.user.id} session={account} />;
  return (
    <ConfigProvider
      locale={zhCN}
      button={{ autoInsertSpace: false }}
      theme={{
        token: {
          fontFamily: 'var(--font)',
          colorPrimary: '#5052d8',
          colorLink: '#4447c5',
          colorText: '#17223b',
          colorTextSecondary: '#636d84',
          colorBorder: '#dce0ea',
          colorBorderSecondary: '#e8eaf1',
          borderRadius: 9,
          controlHeight: 36,
          colorSuccess: '#08785e',
          colorError: '#ba383d',
        },
        components: {
          Button: { primaryShadow: '0 2px 4px #383ab81c', fontWeight: 550 },
          Modal: { borderRadiusLG: 18 },
          Table: { headerBg: '#f7f8fc' },
          Card: { headerFontSize: 16 },
        },
      }}
    >
      <BrowserRouter>
        <Routes>
          <Route path="/" element={<Home account={account} />} />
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
      </BrowserRouter>
    </ConfigProvider>
  );
}
