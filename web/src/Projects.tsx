import { Alert, Button, Form, Input, Spin } from 'antd';
import { ChevronRight, Folder, FolderPlus, Plus } from 'lucide-react';
import { Link, useNavigate } from 'react-router';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createProject, projects, type Session } from './client';
import projectsRules from './Projects.rules';
import styles from './app.module.css';

export default function Projects() {
  const cache = useQueryClient();
  const navigate = useNavigate();
  const list = useQuery({ queryKey: ['projects'], queryFn: projects });
  const create = useMutation({
    mutationFn: createProject,
    onSuccess: (created) => {
      cache.setQueryData<Session>(
        ['session'],
        (s) =>
          s && {
            ...s,
            projects: [
              created,
              ...s.projects.filter((p) => p.id !== created.id),
            ],
          },
      );
      void cache.invalidateQueries({ queryKey: ['projects'] });
      navigate('/projects/' + created.id);
    },
  });
  return (
    <main className={styles.projects}>
      <div className={styles.first}>
        <FolderPlus size={25} />
        <h2>{list.data?.length ? '创建项目' : '开始第一个项目'}</h2>
        <p>项目成员可以共同处理任务、查看执行过程和验收结果。</p>
        <Form<{ name: string }>
          layout="vertical"
          requiredMark={false}
          onFinish={(v) => create.mutate(v)}
        >
          <Form.Item name="name" rules={projectsRules} label="项目名称">
            <Input placeholder="例如，版本交付实验" maxLength={100} showCount />
          </Form.Item>
          <Button
            type="primary"
            htmlType="submit"
            loading={create.isPending}
            icon={<Plus size={16} />}
            aria-label="创建项目"
          >
            创建项目
          </Button>
        </Form>
        {create.error && (
          <Alert type="error" role="alert" title={create.error.message} />
        )}
      </div>
      {list.error ? (
        <Alert
          type="error"
          title={list.error.message}
          action={<Button onClick={() => void list.refetch()}>重新加载</Button>}
        />
      ) : list.isPending ? (
        <Spin />
      ) : (
        list.data.length > 0 && (
          <section>
            <h2>我的项目</h2>
            {list.data.map((item) => (
              <Link
                key={item.id}
                to={'/projects/' + item.id}
                className={styles.projectRow}
              >
                <Folder size={19} />
                <strong>{item.name}</strong>
                <ChevronRight size={16} />
              </Link>
            ))}
          </section>
        )
      )}
    </main>
  );
}
