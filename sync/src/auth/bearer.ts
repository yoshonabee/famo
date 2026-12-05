import { isID, isRecord } from '../protocol'
import { AUTH_UNAVAILABLE } from './types'
import type { Authenticator, AuthFailure, Identity } from './types'

/**
 * The RPC contract a token verifier Worker implements. The sync Worker calls
 * it through a Service Binding for every request in bearer mode.
 *
 * `verify` returns null for a token it does not accept (unknown, expired or
 * revoked). Any thrown error or malformed result is treated as the verifier
 * being unavailable, and the request fails closed with HTTP 503.
 */
export interface TokenVerifier {
  verify(token: string, audience: 'sync'): Promise<VerifiedToken | null>
}

export interface VerifiedToken {
  /** Opaque account identifier, `[A-Za-z0-9_-]{1,128}`. */
  accountID: string
  /** Optional session identifier, `[A-Za-z0-9_-]{1,128}`. */
  sessionID?: string | null
  /** When the token expires, in milliseconds since the epoch. */
  expiresAt: number
  /** Whether the account may sync, and until when (milliseconds or null). */
  sync: { allowed: boolean; until: number | null }
}

const VERIFY_TIMEOUT_MS = 5000
// RFC 6750 b64token, bounded so a verifier never receives oversized input.
const TOKEN = /^Bearer ([A-Za-z0-9._~+/-]{1,4096}=*)$/

const INVALID_TOKEN: AuthFailure = {
  status: 401,
  body: { error: 'Invalid or expired token', code: 'invalid_token' },
  headers: { 'WWW-Authenticate': 'Bearer error="invalid_token"' },
}

const MISSING_TOKEN: AuthFailure = {
  status: 401,
  body: { error: 'Missing bearer token', code: 'invalid_token' },
  headers: { 'WWW-Authenticate': 'Bearer' },
}

/**
 * Bearer mode: `Authorization: Bearer <token>` is verified by a bound token
 * verifier service. Every identity is a service client; the deployment does
 * not serve the web app.
 */
export function bearerAuthenticator(
  verifier: TokenVerifier | undefined,
  timeoutMs = VERIFY_TIMEOUT_MS,
): Authenticator {
  return {
    mode: 'bearer',
    servesWeb: false,
    async authenticate(request) {
      const header = request.headers.get('Authorization')
      if (header === null) return MISSING_TOKEN
      const token = header.match(TOKEN)?.[1]
      if (!token) return INVALID_TOKEN
      if (!verifier) return AUTH_UNAVAILABLE

      let result: unknown
      let timer: ReturnType<typeof setTimeout> | undefined
      try {
        result = await Promise.race([
          verifier.verify(token, 'sync'),
          new Promise((_, reject) => {
            timer = setTimeout(
              () => reject(new Error('Token verifier timed out')),
              timeoutMs,
            )
          }),
        ])
      } catch {
        console.error('Famo sync token verification failed')
        return AUTH_UNAVAILABLE
      } finally {
        if (timer !== undefined) clearTimeout(timer)
      }
      if (result === null) return INVALID_TOKEN
      const identity = parseVerifiedToken(result)
      if (!identity) {
        console.error('Famo sync token verifier returned a malformed result')
        return AUTH_UNAVAILABLE
      }
      if (identity.expiresAt! <= Date.now()) return INVALID_TOKEN
      return identity
    },
  }
}

function isTime(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
}

export function parseVerifiedToken(value: unknown): Identity | null {
  if (
    !isRecord(value) ||
    !isID(value.accountID) ||
    !(
      value.sessionID === undefined ||
      value.sessionID === null ||
      isID(value.sessionID)
    ) ||
    !isTime(value.expiresAt) ||
    !isRecord(value.sync) ||
    typeof value.sync.allowed !== 'boolean' ||
    !(value.sync.until === null || isTime(value.sync.until))
  )
    return null
  return {
    accountID: value.accountID,
    ...(value.sessionID ? { sessionID: value.sessionID } : {}),
    service: true,
    expiresAt: value.expiresAt,
    sync: { allowed: value.sync.allowed, until: value.sync.until },
  }
}
