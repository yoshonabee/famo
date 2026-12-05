/** Whether an account may sync, and until when (milliseconds since the epoch). */
export interface SyncCapability {
  allowed: boolean
  until: number | null
}

/** The identity an authenticator resolved from a request. */
export interface Identity {
  /** Opaque account identifier, `[A-Za-z0-9_-]{1,128}`. */
  accountID: string
  /** Optional session identifier, used to disconnect one client. */
  sessionID?: string
  /** A non-browser client: Origin and web protocol checks do not apply. */
  service: boolean
  /** When this identity stops being valid, in milliseconds since the epoch. */
  expiresAt?: number
  sync: SyncCapability
}

/** A rejected request, rendered as a JSON error response. */
export interface AuthFailure {
  status: 401 | 403 | 503
  body: { error: string; code?: string }
  headers?: Record<string, string>
}

export type AuthMode = 'access' | 'local' | 'bearer'

export interface Authenticator {
  readonly mode: AuthMode | 'invalid'
  /** Whether the deployment serves the mobile web app. */
  readonly servesWeb: boolean
  /**
   * Resolves the identity behind a request. `api` is true for sync API
   * routes, which service clients may use, and false for web pages.
   */
  authenticate(request: Request, api: boolean): Promise<Identity | AuthFailure>
}

export const ALWAYS_ALLOWED: SyncCapability = { allowed: true, until: null }

export const ACCESS_DENIED: AuthFailure = {
  status: 403,
  body: { error: 'Access denied' },
}

export const AUTH_UNAVAILABLE: AuthFailure = {
  status: 503,
  body: {
    error: 'Token verification is unavailable',
    code: 'auth_unavailable',
  },
  headers: { 'Retry-After': '5' },
}

export function isFailure(
  result: Identity | AuthFailure,
): result is AuthFailure {
  return 'status' in result
}

export function syncAllowed(
  { allowed, until }: SyncCapability,
  now = Date.now(),
): boolean {
  return allowed && (until === null || until > now)
}

/** Formats epoch milliseconds as an ISO 8601 UTC time, like other protocol times. */
export function isoTime(milliseconds: number): string {
  return new Date(milliseconds).toISOString().replace('.000Z', 'Z')
}

// The verifier reports times in milliseconds; the HTTP body uses ISO 8601.
export function syncNotAllowed(capability: SyncCapability) {
  return {
    error: 'Sync is not allowed for this account',
    code: 'sync_not_allowed',
    until: capability.until === null ? null : isoTime(capability.until),
  } as const
}
