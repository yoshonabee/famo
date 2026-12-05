// Deployment settings read from Worker variables. Every value has a default
// suitable for a personal deployment; "0" disables a quota.
export interface SettingsBindings {
  SYNC_MAX_TASKS?: string
  SYNC_MAX_PROJECTS?: string
  SYNC_MAX_BOARDS?: string
  SYNC_MAX_STORED_BYTES?: string
  SYNC_CHANGE_RETENTION_DAYS?: string
  SYNC_TOMBSTONE_RETENTION_DAYS?: string
  SYNC_COMPACTION_INTERVAL_SECONDS?: string
  SYNC_RATE_LIMIT_RETRY_AFTER?: string
}

export interface Quotas {
  tasks: number
  projects: number
  boards: number
  storedBytes: number
}

export interface Retention {
  changeSeconds: number
  tombstoneSeconds: number
  intervalSeconds: number
}

export const DEFAULT_QUOTAS: Quotas = {
  tasks: 50_000,
  projects: 500,
  boards: 200,
  storedBytes: 256 * 1024 * 1024,
}

const DAY = 24 * 60 * 60

function setting(value: string | undefined, fallback: number): number {
  if (value === undefined || value.trim() === '') return fallback
  const number = Number(value)
  return Number.isFinite(number) && number >= 0 ? number : fallback
}

export function quotas(env: SettingsBindings): Quotas {
  return {
    tasks: Math.floor(setting(env.SYNC_MAX_TASKS, DEFAULT_QUOTAS.tasks)),
    projects: Math.floor(
      setting(env.SYNC_MAX_PROJECTS, DEFAULT_QUOTAS.projects),
    ),
    boards: Math.floor(setting(env.SYNC_MAX_BOARDS, DEFAULT_QUOTAS.boards)),
    storedBytes: Math.floor(
      setting(env.SYNC_MAX_STORED_BYTES, DEFAULT_QUOTAS.storedBytes),
    ),
  }
}

export function retention(env: SettingsBindings): Retention {
  const changeSeconds = setting(env.SYNC_CHANGE_RETENTION_DAYS, 30) * DAY
  // A tombstone is itself a change, so it is never dropped before its history.
  const tombstoneSeconds = Math.max(
    changeSeconds,
    setting(env.SYNC_TOMBSTONE_RETENTION_DAYS, 180) * DAY,
  )
  return {
    changeSeconds,
    tombstoneSeconds,
    intervalSeconds: setting(env.SYNC_COMPACTION_INTERVAL_SECONDS, DAY),
  }
}

export function retryAfterSeconds(env: SettingsBindings): number {
  return Math.max(1, Math.ceil(setting(env.SYNC_RATE_LIMIT_RETRY_AFTER, 60)))
}
