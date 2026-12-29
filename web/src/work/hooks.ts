import {
  useInfiniteQuery,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query';
import { useOutletContext } from 'react-router';
import type { Project, ProjectMember, Session } from '../client';
import { boardAPI, inbox, type Plan, type Schema } from './api';

export type Workspace = {
  session: Session;
  project: Project;
  members: ProjectMember[];
  canWrite: boolean;
  isOwner: boolean;
  api: ReturnType<typeof boardAPI>;
  connect: (agent: string, plan?: Plan) => void;
};

export function useWorkspace() {
  return useOutletContext<Workspace>();
}

export function useExecutors({ session, project, api, canWrite }: Workspace) {
  return useQuery({
    queryKey: ['work', session.user.id, project.id, 'executors'],
    queryFn: api.executors,
    enabled: canWrite,
    refetchInterval: 5000,
  });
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
    owner_id?: string;
    unassigned?: boolean;
    trial?: boolean;
    plan_candidate?: boolean;
    status?: Schema['WorkTaskStatus'];
  } = {},
  enabled = true,
) {
  const { project, session, api } = useWorkspace();
  return useInfiniteQuery({
    queryKey: ['work', session.user.id, project.id, 'tasks', filter],
    enabled,
    initialPageParam: undefined as number | undefined,
    queryFn: ({ pageParam }) =>
      api.tasks({ ...filter, limit: 50, before: pageParam }),
    getNextPageParam: (page) => page.next_before,
    refetchInterval: 6000,
  });
}

export function useKnowledge(q: string, tag = '', include = false) {
  const { project, session, api } = useWorkspace();
  return useInfiniteQuery({
    queryKey: [
      'work',
      session.user.id,
      project.id,
      'knowledge',
      q,
      tag,
      include,
    ],
    queryFn: ({ pageParam }) =>
      api.knowledge({
        q: q || undefined,
        tag: tag || undefined,
        cursor: pageParam,
        include_archived: include,
      }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (page) => page.next_cursor,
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
