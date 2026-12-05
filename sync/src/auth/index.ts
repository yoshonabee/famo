import { accessAuthenticator } from './access'
import type { AccessBindings } from './access'
import { bearerAuthenticator } from './bearer'
import type { TokenVerifier } from './bearer'
import { localAuthenticator } from './local'
import { ACCESS_DENIED } from './types'
import type { Authenticator } from './types'

export type { AccessBindings } from './access'
export type { TokenVerifier, VerifiedToken } from './bearer'
export * from './types'

export interface AuthBindings extends AccessBindings {
  /** access | local | bearer. Unset keeps the earlier inference. */
  AUTH_MODE?: string
  LOCAL_SYNC_TOKEN?: string
  TOKEN_VERIFIER?: TokenVerifier
}

const MISCONFIGURED: Authenticator = {
  mode: 'invalid',
  servesWeb: false,
  authenticate: async () => ACCESS_DENIED,
}

/**
 * Selects the authenticator from AUTH_MODE. Without AUTH_MODE, a deployment
 * that only sets LOCAL_SYNC_TOKEN runs in local test mode and every other
 * deployment uses Cloudflare Access, as before AUTH_MODE existed. An unknown
 * mode rejects every request.
 */
export function selectAuthenticator(env: AuthBindings): Authenticator {
  switch (env.AUTH_MODE?.trim().toLowerCase() || inferMode(env)) {
    case 'access':
      return accessAuthenticator(env)
    case 'local':
      return localAuthenticator(env.LOCAL_SYNC_TOKEN)
    case 'bearer':
      return bearerAuthenticator(env.TOKEN_VERIFIER)
    default:
      return MISCONFIGURED
  }
}

function inferMode(env: AuthBindings): 'access' | 'local' {
  const accessConfigured = [
    env.ACCESS_HOST,
    env.ACCESS_ISSUER,
    env.ACCESS_AUDIENCE,
    env.ACCESS_SYNC_AUDIENCE,
    env.ACCESS_EMAIL,
    env.ACCESS_SERVICE_CLIENT_ID,
    env.ACCESS_ACCOUNT_ID,
  ].some(Boolean)
  return !accessConfigured && env.LOCAL_SYNC_TOKEN ? 'local' : 'access'
}
