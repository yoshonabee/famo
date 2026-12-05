import { ACCESS_DENIED, ALWAYS_ALLOWED } from './types'
import type { Authenticator } from './types'

const LOOPBACK = ['127.0.0.1', '[::1]', 'localhost']

/**
 * Local test mode: a loopback-only deployment that accepts an explicit test
 * token from service clients and same-origin requests from the browser.
 */
export function localAuthenticator(token: string | undefined): Authenticator {
  return {
    mode: 'local',
    servesWeb: true,
    async authenticate(request, api) {
      const url = new URL(request.url)
      if (!token || !LOOPBACK.includes(url.hostname)) return ACCESS_DENIED
      const auth = request.headers.get('Authorization')
      if (api && auth !== null) {
        return auth === `Bearer ${token}`
          ? { accountID: 'personal', service: true, sync: ALWAYS_ALLOWED }
          : ACCESS_DENIED
      }
      // Chromium omits Sec-Fetch-Site on a loopback WebSocket handshake.
      const sameOriginSocket =
        url.pathname === '/api/sync/events' &&
        request.headers.get('Upgrade')?.toLowerCase() === 'websocket' &&
        request.headers.get('Origin') === url.origin
      if (
        api &&
        request.headers.get('Sec-Fetch-Site') !== 'same-origin' &&
        !sameOriginSocket
      )
        return ACCESS_DENIED
      return { accountID: 'personal', service: false, sync: ALWAYS_ALLOWED }
    },
  }
}
