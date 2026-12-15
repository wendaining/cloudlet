import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { Activity, Detail, Run } from './api';
import { useWorkspace } from './hooks';

type Item = { id: string | number };
type Page<T extends Item> = { items: T[]; next?: T['id'] };

export function appendPage<T extends Item>(
  current: Page<T>,
  cursor: T['id'],
  older: Page<T>,
): Page<T> {
  if (current.next !== cursor) return current;
  return { items: [...current.items, ...older.items], next: older.next };
}

// The detail endpoint returns a sliding window. IDs of adjacent task events
// need not be consecutive, so only a shared record establishes continuity.
export function joinPages<T extends Item>(
  head: T[],
  saved: Page<T>,
): Page<T> | undefined {
  if (head[0] === saved.items[0]) return saved;
  const boundary = head.at(-1)?.id;
  const index = saved.items.findIndex((item) => item.id === boundary);
  if (index === -1) return;
  return {
    items: [...head, ...saved.items.slice(index + 1)],
    next: saved.next,
  };
}

function useHistory<T extends Item>(
  key: readonly string[],
  head: Page<T>,
  read: (before: T['id']) => Promise<Page<T>>,
) {
  type Match = (item: T) => boolean;
  const cache = useQueryClient();
  const fetchPage = (before: T['id']) =>
    cache.fetchQuery({
      queryKey: [...key, 'before', before],
      queryFn: () => read(before),
      gcTime: 0,
    });

  async function readUntil(before: T['id'], match?: Match): Promise<Page<T>> {
    const items: T[] = [];
    let page = await fetchPage(before);
    while (match && page.next !== undefined && !page.items.some(match)) {
      items.push(...page.items);
      page = await fetchPage(page.next);
    }
    return { items: [...items, ...page.items], next: page.next };
  }

  const [saved, save] = useState<Page<T>>();
  const joined = saved ? joinPages(head.items, saved) : head;
  const gap = useQuery({
    queryKey: [...key, head.items[0]?.id, saved?.items[0]?.id, saved?.next],
    enabled: !joined,
    gcTime: 0,
    queryFn: async () => {
      if (!saved || head.next === undefined) return head;
      const older = await readUntil(
        head.next,
        (item) => item.id === saved.items[0].id,
      );
      const items = [...head.items, ...older.items];
      return joinPages(items, saved) ?? { items, next: older.next };
    },
  });
  const current = joined ?? gap.data ?? saved ?? head;
  if (saved && current !== saved) save(current);
  const more = useMutation({
    mutationFn: (page: { items: T[]; next: T['id']; match?: Match }) =>
      readUntil(page.next, page.match),
    onSuccess: (older, page) =>
      save((latest) => appendPage(latest ?? page, page.next, older)),
  });
  const load = (match?: Match) => {
    if (more.isPending || gap.isFetching) return;
    if (match && current.items.some(match)) {
      // Keep the selected attempt visible when the next poll moves the window.
      if (!saved) save(current);
      return;
    }
    if (gap.error) void gap.refetch();
    else if (current.next !== undefined)
      more.mutate({ items: current.items, next: current.next, match });
  };
  return {
    items: current.items,
    hasMore: current.next !== undefined || !!gap.error,
    load: () => load(),
    find: load,
    loading: more.isPending || gap.isFetching,
    error: more.error ?? gap.error,
  };
}

export function useTimeline(detail: Detail) {
  const { session, project, api } = useWorkspace();
  const id = detail.task.id;
  const key = ['work', session.user.id, project.id, id];
  const activity = useHistory<Activity>(
    [...key, 'activity'],
    {
      items: detail.activity,
      next:
        detail.activity.length >= 50 ? detail.activity.at(-1)?.id : undefined,
    },
    async (before) => {
      const page = await api.activity(id, { before, limit: 50 });
      return { items: page.events, next: page.next_before };
    },
  );
  const earliest = detail.runs.at(-1);
  const runs = useHistory<Run>(
    [...key, 'attempts'],
    {
      items: detail.runs,
      next: earliest && earliest.attempt > 1 ? earliest.id : undefined,
    },
    async (before) => {
      const page = await api.runs({ task_id: id, before, limit: 20 });
      return { items: page.runs, next: page.next_before };
    },
  );
  return {
    activity,
    runs,
    showRun: (runID: string) => {
      runs.find((run) => run.id === runID);
      activity.find((event) => event.run_id === runID);
    },
  };
}
