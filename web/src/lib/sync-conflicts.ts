import { useEffect } from 'react'
import { useQuery } from '@tanstack/react-query'
import type { Task } from './api'
import { request } from './api'
import { isCloudWeb } from './environment'

export const conflictFields = [
  'title',
  'notes',
  'date',
  'project',
  'completed',
  'links',
] as const
export type ConflictField = (typeof conflictFields)[number]
export type ConflictSide = 'local' | 'remote'
export type ConflictKind =
  'edited' | 'local_deleted' | 'remote_deleted' | 'remote_missing'

export type TaskConflict = {
  task_id: string
  kind: ConflictKind
  local: Task
  remote: Task | null
  local_version: number
  remote_version: number
  fields: ConflictField[]
  mergeable: boolean
}

export type SyncProject = {
  id: string
  name: string
  color: string
  position: number | null
}
export type SyncBoard = {
  id: string
  name: string
  icon: string
  project_ids: string[]
}
export type CollectionContent = { projects: SyncProject[]; boards: SyncBoard[] }

export type CollectionConflict = {
  local: CollectionContent
  remote: CollectionContent
  local_token: string
  remote_version: number
}

export type SyncConflicts = {
  count: number
  tasks: TaskConflict[]
  collections: CollectionConflict | null
}

export type ConflictFailure = {
  task_id?: string
  target: 'task' | 'collections'
  status: number
  error: string
}

export type ConflictResult = SyncConflicts & { failures: ConflictFailure[] }

export const syncConflictsKey = ['sync-conflicts'] as const

// Conflicts are stored in the local database. The cloud web reloads the
// latest version instead, so it never has conflicts to review here.
// Polling runs only while the page is visible; returning to the page or
// focusing the window checks again right away.
export function useSyncConflicts(poll: boolean) {
  const query = useQuery({
    queryKey: syncConflictsKey,
    queryFn: ({ signal }) =>
      request<SyncConflicts>('/sync/conflicts', undefined, signal),
    enabled: !isCloudWeb,
    refetchInterval: poll ? 10_000 : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: true,
    retry: false,
  })
  const { refetch } = query
  useEffect(() => {
    if (isCloudWeb) return
    const check = () => {
      if (document.visibilityState === 'visible') void refetch()
    }
    window.addEventListener('focus', check)
    document.addEventListener('visibilitychange', check)
    return () => {
      window.removeEventListener('focus', check)
      document.removeEventListener('visibilitychange', check)
    }
  }, [refetch])
  return query
}

export function resolveTaskConflict(
  conflict: TaskConflict,
  choice: ConflictSide | 'merge',
  fields?: Partial<Record<ConflictField, ConflictSide>>,
) {
  return request<ConflictResult>(
    `/sync/conflicts/tasks/${encodeURIComponent(conflict.task_id)}/resolve`,
    {
      choice,
      local_version: conflict.local_version,
      remote_version: conflict.remote_version,
      ...(choice === 'merge' ? { fields } : {}),
    },
  )
}

export function resolveCollectionConflict(
  conflict: CollectionConflict,
  choice: ConflictSide,
) {
  return request<ConflictResult>('/sync/conflicts/collections/resolve', {
    choice,
    local_token: conflict.local_token,
    remote_version: conflict.remote_version,
  })
}

export function resolveAllConflicts(
  conflicts: SyncConflicts,
  choice: ConflictSide,
) {
  return request<ConflictResult>('/sync/conflicts/resolve-all', {
    choice,
    tasks: conflicts.tasks.map(
      ({ task_id, local_version, remote_version }) => ({
        task_id,
        local_version,
        remote_version,
      }),
    ),
    collections: conflicts.collections && {
      local_token: conflicts.collections.local_token,
      remote_version: conflicts.collections.remote_version,
    },
  })
}
