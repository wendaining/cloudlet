import { useEffect } from 'react';
import type { UseQueryResult } from '@tanstack/react-query';
import { WorkAPIError, type Detail } from './api';

export function taskSessionKey(user: string, project: string) {
  return `cloudlet.task.${user}.${project}`;
}

export function taskEntryPath(project: string, id: string | null) {
  const board = `/projects/${project}`;
  // Only a single UUID can come from storage. The API verifies its ownership.
  return id && /^[a-f\d]{8}-(?:[a-f\d]{4}-){3}[a-f\d]{12}$/i.test(id)
    ? `${board}/tasks/${id}`
    : board;
}

export function useRememberTask(
  user: string,
  project: string,
  selected: string | undefined,
  detail: UseQueryResult<Detail, Error>,
) {
  const { data, error } = detail;
  useEffect(() => {
    if (!selected) return;
    const key = taskSessionKey(user, project);
    if (error) {
      if (
        error instanceof WorkAPIError &&
        [403, 404].includes(error.status) &&
        sessionStorage.getItem(key) === selected
      ) {
        sessionStorage.removeItem(key);
      }
      return;
    }
    if (data?.task.id === selected && data.task.project_id === project)
      sessionStorage.setItem(key, selected);
  }, [user, project, selected, data, error]);
}
