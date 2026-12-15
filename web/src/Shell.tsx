import { Suspense, useState, useEffect } from 'react';
import {
  Button,
  Checkbox,
  Dropdown,
  Drawer,
  Modal,
  Result,
  Spin,
  Typography,
} from 'antd';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Link,
  NavLink,
  Outlet,
  useLocation,
  useNavigate,
  useParams,
} from 'react-router';
import {
  Activity,
  BookOpenText,
  Check,
  ChevronDown,
  ChevronsUpDown,
  CircleHelp,
  FolderKanban,
  Folders,
  GitFork,
  Inbox,
  ListTodo,
  LogOut,
  Menu,
  SlidersHorizontal,
  Target,
  Terminal,
} from 'lucide-react';
import { Brand } from './Brand';
import {
  environment,
  logout,
  project,
  projectMembers,
  version,
  type Session,
} from './client';
import { boardAPI } from './work/api';
import { ExecutorList } from './work/Executors';
import { lastProject, useInbox, type Workspace } from './work/hooks';
import styles from './shell.module.css';

export function Shell({ session }: { session: Session }) {
  const [menu, setMenu] = useState(false);
  const [info, setInfo] = useState<'environment' | 'agent'>();
  const [agent, setAgent] = useState('codex');
  function connect(name: string) {
    setAgent(name);
    setInfo('agent');
  }
  const { projectID } = useParams();
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const cache = useQueryClient();
  const user = session.user;
  const current = lastProject(session);
  const site = useQuery({
    queryKey: ['project', projectID],
    queryFn: () => project(projectID!),
    enabled: !!projectID,
  });
  const members = useQuery({
    queryKey: ['project-members', user.id, projectID],
    queryFn: () => projectMembers(projectID!),
    enabled: !!projectID && !!site.data,
  });
  const role = members.data?.find((m) => m.user_id === user.id)?.role;
  useEffect(() => {
    if (
      projectID &&
      (role || session.projects.some((item) => item.id === projectID))
    )
      sessionStorage.setItem(`cloudlet.project.${user.id}`, projectID);
  }, [projectID, role, user.id, session.projects]);
  const inbox = useInbox(user.id);
  const pending = inbox.data?.requests.length ?? 0;
  const unread = inbox.data?.unread_updates ?? 0;
  const signOut = useMutation({
    mutationFn: logout,
    // Start the next session at the root without reusing the outgoing account's router or cache.
    onSuccess: () => window.location.replace('/'),
  });
  const selected = projectID ? site.data : current;
  const root = selected ? `/projects/${selected.id}` : null;
  const p = pathname.split('/')[3];
  const section = !projectID
    ? pathname === '/inbox'
      ? '收件箱'
      : '全部项目'
    : ({
        goals: '目标',
        knowledge: '知识库',
        runs: '执行记录',
        evolution: '功能演化',
        tools: '项目工具',
      }[p] ?? '任务板');
  const close = () => setMenu(false);
  const nav = (
    <div className={styles.navContent}>
      <Link className={styles.logo} to="/" onClick={close}>
        <Brand />
      </Link>
      <Dropdown
        trigger={['click']}
        placement="bottomLeft"
        menu={{
          items: [
            ...session.projects.map((item) => ({
              key: item.id,
              label: item.name,
              icon:
                item.id === selected?.id ? (
                  <Check size={15} />
                ) : (
                  <FolderKanban size={15} />
                ),
            })),
            { type: 'divider' as const },
            { key: 'projects', label: '管理项目', icon: <Folders size={15} /> },
          ],
          onClick: ({ key }) => {
            close();
            navigate(key === 'projects' ? '/projects' : `/projects/${key}`);
          },
        }}
      >
        <button className={styles.switch} aria-label="切换项目">
          <span className={styles.projectIcon}>
            <FolderKanban size={17} />
          </span>
          <strong>{selected?.name ?? '选择项目'}</strong>
          <ChevronsUpDown size={15} />
        </button>
      </Dropdown>
      <nav aria-label="主导航" onClick={close}>
        <NavLink to="/inbox" aria-label="收件箱">
          <span className={styles.inboxIcon}>
            <Inbox size={18} />
            {unread > 0 && (
              <span
                className={styles.unread}
                role="img"
                aria-label={`${unread} 条未读更新`}
                title={`${unread} 条未读更新`}
              />
            )}
          </span>
          收件箱
          {pending > 0 && (
            <span
              className={styles.count}
              role="img"
              aria-label={`${pending} 个待答复请求`}
              title={`${pending} 个待答复请求`}
            >
              {pending}
            </span>
          )}
        </NavLink>
        <NavLink to="/projects" end>
          <Folders size={18} />
          全部项目
        </NavLink>
        {root && (
          <>
            <div className={styles.divider} />
            <NavLink
              to={root}
              end
              className={section === '任务板' ? styles.active : undefined}
            >
              <ListTodo size={18} />
              任务板
            </NavLink>
            <NavLink to={root + '/runs'}>
              <Activity size={18} />
              执行记录
            </NavLink>
            <NavLink to={root + '/goals'}>
              <Target size={18} />
              目标
            </NavLink>
            <NavLink to={root + '/knowledge'}>
              <BookOpenText size={18} />
              知识库
            </NavLink>
            <NavLink to={root + '/evolution'}>
              <GitFork size={18} />
              功能演化
            </NavLink>
            <div className={styles.divider} />
            <NavLink to={root + '/tools'}>
              <SlidersHorizontal size={18} />
              项目工具
            </NavLink>
          </>
        )}
      </nav>
      <div className={styles.navBottom}>
        <button
          onClick={() => {
            close();
            setInfo('environment');
          }}
        >
          <CircleHelp size={17} />
          运行环境
        </button>
        <div className={styles.profile}>
          <span>{user.email[0]?.toUpperCase()}</span>
          <span title={user.email}>{user.email}</span>
          <button
            disabled={signOut.isPending}
            onClick={() => signOut.mutate()}
            title="退出登录"
            aria-label="退出登录"
          >
            <LogOut size={16} />
          </button>
        </div>
      </div>
    </div>
  );
  const workspace: Workspace | undefined =
    projectID && site.data && members.data && role
      ? {
          session,
          project: site.data,
          members: members.data,
          canWrite: role !== 'viewer',
          isOwner: role === 'owner',
          api: boardAPI(projectID),
          connect,
        }
      : undefined;
  const loadError = site.error ?? members.error;
  return (
    <div className={styles.shell}>
      <aside className={styles.rail}>{nav}</aside>
      <Drawer
        placement="left"
        open={menu}
        onClose={close}
        closable={false}
        destroyOnHidden
        size={268}
        styles={{ body: { padding: 0 } }}
      >
        {nav}
      </Drawer>
      <div className={styles.stage}>
        <header className={styles.top}>
          <button
            className={styles.menu}
            aria-label="打开导航"
            onClick={() => setMenu(true)}
          >
            <Menu size={20} />
          </button>
          <div className={styles.trail}>
            {projectID && site.data ? (
              <>
                <Link to={`/projects/${projectID}`}>{site.data.name}</Link>
                <span>/</span>
              </>
            ) : null}
            <h1>{section}</h1>
          </div>
          {workspace?.canWrite && (
            <button className={styles.agent} onClick={() => connect('codex')}>
              <Terminal size={16} />
              连接执行端
              <ChevronDown size={13} />
            </button>
          )}
        </header>
        {signOut.error && <p role="alert">{signOut.error.message}</p>}
        <div className={styles.surface} key={projectID ?? 'all'}>
          <Suspense
            fallback={
              <div className={styles.busy}>
                <Spin />
              </div>
            }
          >
            {projectID &&
            (site.isPending || (site.data && members.isPending)) ? (
              <div className={styles.busy}>
                <Spin />
              </div>
            ) : projectID && loadError ? (
              <Result
                status="error"
                title={loadError.message}
                extra={
                  <Button onClick={() => void cache.invalidateQueries()}>
                    重新加载
                  </Button>
                }
              />
            ) : projectID && !workspace ? (
              <Result
                status="404"
                title="项目不存在或没有访问权限"
                extra={<Link to="/projects">返回项目列表</Link>}
              />
            ) : (
              <Outlet context={workspace ?? { session }} />
            )}
          </Suspense>
        </div>
      </div>
      <Modal
        title={info === 'agent' ? '连接本地 Codex' : '环境概览'}
        open={!!info}
        onCancel={() => setInfo(undefined)}
        footer={null}
        destroyOnHidden
      >
        {info === 'agent' && workspace?.canWrite ? (
          <>
            <ExecutorList
              workspace={workspace}
              agent={agent}
              select={setAgent}
            />
            <Connect
              key={agent}
              projectID={workspace.project.id}
              email={user.email}
              agent={agent}
            />
          </>
        ) : info === 'environment' ? (
          <Environment />
        ) : null}
      </Modal>
    </div>
  );
}

function Environment() {
  const env = useQuery({ queryKey: ['environment'], queryFn: environment });
  const build = useQuery({ queryKey: ['version'], queryFn: version });
  if (env.error || build.error)
    return <p role="alert">{env.error?.message ?? build.error?.message}</p>;
  if (!env.data || !build.data) return <Spin />;
  return (
    <dl className={styles.env}>
      <dt>实例</dt>
      <dd>{env.data.instance}</dd>
      <dt>数据库版本</dt>
      <dd>{env.data.database_version}</dd>
      <dt>构建版本</dt>
      <dd>{build.data.version}</dd>
      <dt>提交标识</dt>
      <dd>{build.data.commit}</dd>
    </dl>
  );
}

function Connect({
  projectID,
  email,
  agent,
}: {
  projectID: string;
  email: string;
  agent: string;
}) {
  const [write, setWrite] = useState(false);
  const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
  const line = [
    'cloudlet agent watch',
    `--endpoint ${quote(location.origin)}`,
    `--project ${projectID}`,
    `--email ${quote(email)}`,
    `--name ${quote(agent)} --workspace "$PWD"`,
    ...(write ? ['--sandbox workspace-write'] : []),
    '-- go test ./...',
  ].join(' \\\n  ');
  return (
    <div className={styles.connect}>
      <p>
        登录 Codex，进入可信的 Git 工作目录。把 <code>go test ./...</code>{' '}
        换成项目的验收命令。
      </p>
      <Checkbox
        checked={write}
        onChange={(event) => setWrite(event.target.checked)}
      >
        允许 Codex 修改工作目录
      </Checkbox>
      <Typography.Paragraph
        copyable={{ text: line, tooltips: ['复制命令', '已复制'] }}
      >
        <code>{line}</code>
      </Typography.Paragraph>
      <p>
        在终端执行命令并输入 Cloudlet 密码。分派任务时选择 <b>{agent}</b>。
      </p>
    </div>
  );
}
