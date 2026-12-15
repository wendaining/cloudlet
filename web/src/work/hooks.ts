import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import { useOutletContext } from 'react-router';
import type { Project, ProjectMember, Session } from '../client';
import { boardAPI, inbox, type Schema } from './api';

export type Workspace = {
  session: Session;
  project: Project;
  members: ProjectMember[];
  canWrite: boolean;
  isOwner: boolean;
  api: ReturnType<typeof boardAPI>;
  connect: (agent: string) => void;
};

export function useWorkspace() {
  return useOutletContext<Workspace>();
}

export function lastProject(session: Session) {
  const current = sessionStorage.getItem(`cloudlet.project.${session.user.id}`);
  return (
    session.projects.find((item) => item.id === current) ?? session.projects[0]
  );
}

export function useInbox(user: string) {
  return useQuery({
    queryKey: ['work', user, 'inbox'],
    queryFn: inbox,
    refetchInterval: 8000,
  });
}

export function useTasks(
  filter: {
    q?: string;
    mine?: boolean;
    trial?: boolean;
    status?: Schema['WorkTaskStatus'];
  } = {},
) {
  const { project, session, api } = useWorkspace();
  return useInfiniteQuery({
    queryKey: ['work', session.user.id, project.id, 'tasks', filter],
    initialPageParam: undefined as number | undefined,
    queryFn: ({ pageParam }) =>
      api.tasks({ ...filter, limit: 50, before: pageParam }),
    getNextPageParam: (page) => page.next_before,
    refetchInterval: 6000,
  });
}

export function useChange<T = unknown>(onSuccess?: (value: T) => void) {
  const cache = useQueryClient();
  return useMutation({
    mutationFn: (operation: () => Promise<T>) => operation(),
    onSuccess: async (value) => {
      await cache.invalidateQueries({ queryKey: ['work'] });
      onSuccess?.(value);
    },
  });
}
