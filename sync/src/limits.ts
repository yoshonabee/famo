import { limits } from '../protocol-v1.json'
import { isRecord } from './protocol'
import type { Operation } from './protocol'

export { limits }

export interface LimitViolation {
  field: string
  limit: number
}

// Lengths count Unicode code points, matching Go's utf8.RuneCountInString.
export function length(value: string): number {
  let count = 0
  for (const _ of value) count++
  return count
}

export function taskLimitViolation({ task }: Operation): LimitViolation | null {
  if (length(task.title) > limits.title_max_length)
    return { field: 'title', limit: limits.title_max_length }
  if (length(task.description) > limits.description_max_length)
    return { field: 'description', limit: limits.description_max_length }
  if (task.links.length > limits.links_max_count)
    return { field: 'links', limit: limits.links_max_count }
  if (task.links.some(({ url }) => length(url) > limits.link_url_max_length))
    return { field: 'link_url', limit: limits.link_url_max_length }
  return null
}

// Checked before the structural parse so an overlong name is reported as a
// limit rather than as malformed input.
export function collectionsLimitViolation(
  value: unknown,
): LimitViolation | null {
  if (!isRecord(value)) return null
  const tooLong = (entries: unknown, limit: number) =>
    Array.isArray(entries) &&
    entries.some(
      (entry) =>
        isRecord(entry) &&
        typeof entry.name === 'string' &&
        length(entry.name.trim()) > limit,
    )
  if (tooLong(value.projects, limits.project_name_max_length))
    return { field: 'project_name', limit: limits.project_name_max_length }
  if (tooLong(value.boards, limits.board_name_max_length))
    return { field: 'board_name', limit: limits.board_name_max_length }
  return null
}

export function limitExceeded(violation: LimitViolation) {
  return {
    error: 'Field exceeds sync limit',
    code: 'limit_exceeded',
    ...violation,
  } as const
}

export function quotaExceeded(quota: string, limit: number) {
  return {
    error: 'Sync quota exceeded',
    code: 'quota_exceeded',
    quota,
    limit,
  } as const
}
