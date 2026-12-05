import { WorkerEntrypoint } from 'cloudflare:workers'
import type { TokenVerifier, VerifiedToken } from '../src/auth/bearer'

/**
 * Reference token verifier for the sync Worker's bearer mode. It accepts a
 * fixed list of tokens from the SYNC_TOKENS secret, so a self-hosted
 * deployment can use bearer mode without another service. It also documents
 * the RPC contract that any verifier implements; see docs/sync.md.
 *
 * SYNC_TOKENS is a JSON array. Each entry stores the SHA-256 of a token, not
 * the token itself:
 *
 *   [{ "token_sha256": "<64 hex digits>", "account_id": "personal",
 *      "session_id": "mac", "sync_allowed": true, "sync_until": null }]
 *
 * session_id, sync_allowed (default true) and sync_until (an ISO 8601 time or
 * null) are optional.
 */
interface Env {
  SYNC_TOKENS?: string
}

interface Entry {
  hash: Uint8Array
  accountID: string
  sessionID: string | null
  allowed: boolean
  until: number | null
}

// Clients reconnect their WebSocket after this long, so a token removed from
// the secret stops working for subscriptions within the hour.
const TOKEN_LIFETIME_MS = 60 * 60 * 1000
const ID = /^[A-Za-z0-9_-]{1,128}$/

function parseEntries(value: string | undefined): Entry[] {
  const entries: unknown = JSON.parse(value ?? '[]')
  if (!Array.isArray(entries)) throw new Error('SYNC_TOKENS must be an array')
  return entries.map((entry) => {
    const {
      token_sha256: hash,
      account_id: accountID,
      session_id: sessionID = null,
      sync_allowed: allowed = true,
      sync_until: until = null,
    } = entry ?? {}
    const untilTime = until === null ? null : Date.parse(until)
    if (
      typeof hash !== 'string' ||
      !/^[0-9a-f]{64}$/i.test(hash) ||
      typeof accountID !== 'string' ||
      !ID.test(accountID) ||
      !(
        sessionID === null ||
        (typeof sessionID === 'string' && ID.test(sessionID))
      ) ||
      typeof allowed !== 'boolean' ||
      (untilTime !== null && !Number.isFinite(untilTime))
    )
      throw new Error('Invalid SYNC_TOKENS entry')
    return {
      hash: Uint8Array.from(hash.match(/../g)!, (byte) => parseInt(byte, 16)),
      accountID,
      sessionID,
      allowed,
      until: untilTime,
    }
  })
}

export class StaticTokenVerifier
  extends WorkerEntrypoint<Env>
  implements TokenVerifier
{
  async verify(token: string, audience: 'sync'): Promise<VerifiedToken | null> {
    if (audience !== 'sync' || typeof token !== 'string') return null
    // A malformed secret throws, and the sync Worker answers 503.
    const entries = parseEntries(this.env.SYNC_TOKENS)
    const digest = new Uint8Array(
      await crypto.subtle.digest('SHA-256', new TextEncoder().encode(token)),
    )
    let match: Entry | undefined
    for (const entry of entries) {
      // Compare every entry in constant time.
      if (crypto.subtle.timingSafeEqual(digest, entry.hash)) match ??= entry
    }
    if (!match) return null
    return {
      accountID: match.accountID,
      sessionID: match.sessionID,
      expiresAt: Date.now() + TOKEN_LIFETIME_MS,
      sync: { allowed: match.allowed, until: match.until },
    }
  }
}

// The verifier is only reachable through a Service Binding.
export default {
  fetch: () => new Response('Not found', { status: 404 }),
}
