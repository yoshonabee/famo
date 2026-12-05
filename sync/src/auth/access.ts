import { createRemoteJWKSet, jwtVerify } from 'jose'
import { isID } from '../protocol'
import { ACCESS_DENIED, ALWAYS_ALLOWED } from './types'
import type { Authenticator, AuthFailure, Identity } from './types'

export interface AccessBindings {
  ACCESS_HOST?: string
  ACCESS_ISSUER?: string
  ACCESS_AUDIENCE?: string
  ACCESS_SYNC_AUDIENCE?: string
  ACCESS_EMAIL?: string
  ACCESS_SERVICE_CLIENT_ID?: string
  ACCESS_ACCOUNT_ID?: string
}

let keys:
  { issuer: string; jwks: ReturnType<typeof createRemoteJWKSet> } | undefined

/**
 * Cloudflare Access mode: one deployment serves one account. The browser
 * identity and the service token identity both map to ACCESS_ACCOUNT_ID.
 */
export function accessAuthenticator(env: AccessBindings): Authenticator {
  return {
    mode: 'access',
    servesWeb: true,
    authenticate: (request, api) => authorize(request, env, api),
  }
}

async function authorize(
  request: Request,
  env: AccessBindings,
  api: boolean,
): Promise<Identity | AuthFailure> {
  const url = new URL(request.url)
  const {
    ACCESS_ISSUER: issuer,
    ACCESS_AUDIENCE: audience,
    ACCESS_SYNC_AUDIENCE: apiAudience,
    ACCESS_EMAIL: email,
    ACCESS_SERVICE_CLIENT_ID: clientID,
    ACCESS_ACCOUNT_ID: accountID,
  } = env
  if (
    url.protocol !== 'https:' ||
    url.hostname !== env.ACCESS_HOST ||
    !issuer ||
    !/^https:\/\/[a-z0-9][a-z0-9-]*\.cloudflareaccess\.com$/.test(issuer) ||
    !audience ||
    !email ||
    !isID(accountID)
  )
    return ACCESS_DENIED

  const assertion = request.headers.get('Cf-Access-Jwt-Assertion')
  if (!assertion) return ACCESS_DENIED

  try {
    if (keys?.issuer !== issuer) {
      keys = {
        issuer,
        jwks: createRemoteJWKSet(new URL('/cdn-cgi/access/certs', issuer)),
      }
    }
    const { payload } = await jwtVerify(assertion, keys.jwks, {
      issuer,
      audience: api && apiAudience ? [audience, apiAudience] : audience,
      algorithms: ['RS256'],
      requiredClaims: ['exp', 'iat'],
    })
    if (payload.type !== 'app' || payload.exp === undefined)
      return ACCESS_DENIED
    const expiresAt = payload.exp * 1000
    if (payload.common_name !== undefined) {
      if (
        !api ||
        !clientID ||
        payload.common_name !== clientID ||
        (apiAudience && !hasAudience(payload.aud, apiAudience))
      )
        return ACCESS_DENIED
      return { accountID, service: true, expiresAt, sync: ALWAYS_ALLOWED }
    }
    if (
      typeof payload.email === 'string' &&
      payload.email.toLowerCase() === email.toLowerCase()
    ) {
      return { accountID, service: false, expiresAt, sync: ALWAYS_ALLOWED }
    }
  } catch {
    // Requests with an invalid assertion or unavailable signing keys fail closed.
  }
  return ACCESS_DENIED
}

function hasAudience(
  actual: string | string[] | undefined,
  expected: string,
): boolean {
  return Array.isArray(actual) ? actual.includes(expected) : actual === expected
}
