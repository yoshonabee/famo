import type { QueryClient } from '@tanstack/react-query'
import { notifyTasksChanged } from '@/lib/desktop'
import { isCloudWeb } from '@/lib/environment'
import type { Locale } from '@/lib/i18n'

export type Link = { url: string }
export type Project = {
  id: string
  name: string
  color: string
  workspace_dir: string
  workspace_prompt: string
  version: number
}
export type Board = {
  id: string
  name: string
  icon: string
  project_ids: string[]
  version: number
}
export type BoardInput = Pick<Board, 'name' | 'icon' | 'project_ids'>
export type Task = {
  id: string
  title: string
  scheduled_date: string
  project_id?: string
  description: string
  completed_at: string | null
  deleted_at: string | null
  created_at: string
  updated_at: string
  version: number
  links: Link[]
  // The local API reports the agent connection that wrote the current version.
  agent_write?: AgentWrite
}
export type AgentWrite = {
  token_id: string
  client_name: string
  op: string
  at: string
}
export type Connection = {
  id: string
  kind: 'agent' | 'browser'
  name: string
  scopes: string[]
  created_at: string
  last_used_at: string | null
}
export const signInRequiredEvent = 'famo:sign-in-required'
export type Action = {
  op:
    | 'add_link'
    | 'remove_link'
    | 'update'
    | 'complete_task'
    | 'reopen_task'
    | 'rename'
    | 'delete_item'
  links?: Link[]
  link_index?: number
  scheduled_date?: string
  project_id?: string
  title?: string
  description?: string
}
export class ApiError extends Error {
  constructor(
    message: string,
    public status: number,
    public code?: string,
  ) {
    super(message)
  }
}
export async function request<T>(
  path: string,
  body?: unknown,
  signal?: AbortSignal,
): Promise<T> {
  if (isCloudWeb) {
    const { cloudRequest } = await import('./cloud-api')
    return cloudRequest<T>(path, body)
  }
  const res = await fetch(
    `/api${path}`,
    body === undefined
      ? { signal }
      : {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(body),
          signal,
        },
  )
  const data = await res.json()
  if (res.status === 401 && data.code === 'sign_in_required')
    window.dispatchEvent(new Event(signInRequiredEvent))
  if (!res.ok)
    throw new ApiError(data.error || '操作失敗，請重試', res.status, data.code)
  if (body !== undefined && path.startsWith('/tasks')) void notifyTasksChanged()
  return data as T
}
export async function updateCloudTaskQueries(client: QueryClient) {
  const { getCloudTaskLists } = await import('./cloud-api')
  const lists = getCloudTaskLists()
  if (!lists) return
  client.setQueryData(['tasks'], lists.tasks)
  client.setQueryData<Task[]>(['tasks', 'recently-deleted'], (cached) =>
    cached ? lists.recentlyDeleted : undefined,
  )
}

export function orderSubset<T extends { id: string }>(
  items: T[],
  ids: string[],
) {
  const selected = new Map(
    items
      .filter((item) => ids.includes(item.id))
      .map((item) => [item.id, item]),
  )
  const ordered = ids
    .map((id) => selected.get(id))
    .filter((item): item is T => !!item)
  let index = 0
  return items.map((item) => (selected.has(item.id) ? ordered[index++] : item))
}
function fractionalSecond(timestamp: string) {
  return Number(timestamp.match(/\.\d+/)?.[0] ?? 0)
}

export function compareCompletionTime(a: Task, b: Task) {
  const first = a.completed_at ?? ''
  const second = b.completed_at ?? ''
  // The API includes fractional seconds beyond Date.parse's millisecond precision.
  return (
    Date.parse(second) - Date.parse(first) ||
    fractionalSecond(second) - fractionalSecond(first)
  )
}

export const dateTime = (v: string | null, locale: Locale) =>
  v
    ? new Date(v).toLocaleString(locale, {
        month: 'numeric',
        day: 'numeric',
        hour: '2-digit',
        minute: '2-digit',
      })
    : ''
