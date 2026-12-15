import { useState } from 'react';
import { Alert, Button, Card, Form, Input, Space } from 'antd';
import { Link, NavLink, useParams } from 'react-router';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { renameProject, type Session } from './client';
import projectsRules from './Projects.rules';
import { ProjectMembers } from './ProjectMembers';
import { BrowserSession } from './BrowserSession';
import { OperationList } from './OperationList';
import { ResourceList } from './resources/ResourceList';
import { StaticSiteList } from './StaticSiteList';
import { useWorkspace } from './work/hooks';
import styles from './app.module.css';

const sections = [
  ['settings', '成员与设置'],
  ['resources', '运行资源'],
  ['sites', '站点'],
  ['operations', '操作历史'],
  ['browser', '浏览器'],
];

export default function ProjectDetail() {
  const { project, session, isOwner } = useWorkspace();
  const { section = 'settings' } = useParams();
  const projectID = project.id;
  const cache = useQueryClient();
  const [editing, setEditing] = useState(false);
  const rename = useMutation({
    mutationFn: (name: string) => renameProject(projectID, { name }),
    onSuccess: async (updated) => {
      cache.setQueryData(['project', projectID], updated);
      cache.setQueryData<Session>(
        ['session'],
        (s) =>
          s && {
            ...s,
            projects: s.projects.map((p) => (p.id === projectID ? updated : p)),
          },
      );
      await cache.invalidateQueries({ queryKey: ['projects'] });
      setEditing(false);
    },
  });
  const props = {
    projectID,
    accountID: session.user.id,
    sessionPending: false,
    sessionError: null,
  };
  return (
    <main className={styles.detail}>
      <header className={styles.toolsHead}>
        <h2>{project.name}</h2>
        <Link to="/projects">返回项目列表</Link>
      </header>
      <nav className={styles.toolsNav} aria-label="工具导航">
        {sections.map(([slug, title]) => (
          <NavLink
            key={slug}
            to={`/projects/${project.id}/tools/${slug}`}
            className={section === slug ? styles.selected : undefined}
          >
            {title}
          </NavLink>
        ))}
      </nav>
      {section === 'settings' && (
        <>
          <Card title="项目设置">
            <div className={styles.resource}>
              <b>项目标识</b>
              <code>{projectID}</code>
            </div>
            {isOwner && editing ? (
              <Form<{ name: string }>
                layout="vertical"
                className={styles.renameForm}
                initialValues={{ name: project.name }}
                onFinish={(v) => rename.mutate(v.name)}
              >
                <Form.Item name="name" label="项目名称" rules={projectsRules}>
                  <Input
                    aria-label="项目名称"
                    showCount={{
                      formatter: ({ value }) =>
                        `${Array.from(value).length} / 100`,
                    }}
                  />
                </Form.Item>
                {rename.error && (
                  <Alert
                    type="error"
                    role="alert"
                    title={rename.error.message}
                  />
                )}
                <Space>
                  <Button
                    type="primary"
                    htmlType="submit"
                    loading={rename.isPending}
                  >
                    保存名称
                  </Button>
                  <Button
                    onClick={() => setEditing(false)}
                    disabled={rename.isPending}
                  >
                    取消
                  </Button>
                </Space>
              </Form>
            ) : (
              <div className={styles.resource}>
                <b>项目名称</b>
                <span>{project.name}</span>
                {isOwner && (
                  <Button
                    onClick={() => {
                      rename.reset();
                      setEditing(true);
                    }}
                  >
                    编辑名称
                  </Button>
                )}
              </div>
            )}
            {rename.isSuccess && !editing && (
              <Alert type="success" role="status" title="项目名称已更新" />
            )}
          </Card>
          <ProjectMembers projectID={projectID} accountID={session.user.id} />
        </>
      )}
      {section === 'resources' && <ResourceList />}
      {section === 'sites' && <StaticSiteList {...props} />}
      {section === 'operations' && <OperationList {...props} />}
      {section === 'browser' && (
        <BrowserSession projectID={projectID} accountID={session.user.id} />
      )}
      {!sections.some(([slug]) => slug === section) && (
        <Alert type="warning" title="请选择项目工具" />
      )}
    </main>
  );
}
