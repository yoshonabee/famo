export type SyncEvent =
  { type: 'tasks'; sequence: number } | { type: 'collections'; version: number }

interface Subscription {
  expiresAt: number
  sessionID?: string
  closed?: boolean
}

const MAX_SUBSCRIPTIONS = 32
// Close code for an expired or revoked session; the client reconnects with a
// fresh credential.
const SESSION_CLOSED = 4001

/**
 * One Durable Object per account fans out change notifications to that
 * account's WebSocket subscriptions.
 *
 * - `POST /` broadcasts an event.
 * - `POST /disconnect` with `{sessionID?}` closes one session's sockets, or
 *   all of them, and answers `{closed}`.
 * - Any other request upgrades to a WebSocket. The Worker passes the
 *   identity's expiry and session in internal headers after authenticating.
 *
 * An alarm closes each socket when its session expires, even if no event
 * arrives.
 */
export class SyncEvents {
  constructor(private readonly state: DurableObjectState) {
    state.setWebSocketAutoResponse(
      new WebSocketRequestResponsePair('ping', 'pong'),
    )
  }

  async fetch(request: Request): Promise<Response> {
    if (request.method === 'POST') {
      if (new URL(request.url).pathname === '/disconnect') {
        const { sessionID } = (await request.json()) as { sessionID?: string }
        const closed = this.close(
          (subscription) =>
            sessionID === undefined || subscription.sessionID === sessionID,
          'Session revoked',
        )
        await this.schedule()
        return Response.json({ closed })
      }

      const event = await request.text()
      const now = Date.now()
      for (const socket of this.state.getWebSockets()) {
        const { expiresAt, closed } =
          socket.deserializeAttachment() as Subscription
        if (closed) continue
        try {
          if (expiresAt <= now) socket.close(SESSION_CLOSED, 'Session expired')
          else socket.send(event)
        } catch {
          // A closing socket will reconnect and catch up from D1.
        }
      }
      return new Response(null, { status: 204 })
    }

    if (this.state.getWebSockets().length >= MAX_SUBSCRIPTIONS)
      return new Response('Too many subscriptions', { status: 429 })

    const account = request.headers.get('X-Famo-Sync-Account')!
    const expiresAt = Number(request.headers.get('X-Famo-Session-Expiry'))
    const sessionID = request.headers.get('X-Famo-Session-ID') ?? undefined
    if (!(expiresAt > Date.now()))
      return new Response('Session expired', { status: 403 })

    const [client, server] = Object.values(new WebSocketPair())
    this.state.acceptWebSocket(server)
    server.serializeAttachment({
      expiresAt,
      ...(sessionID ? { sessionID } : {}),
    } satisfies Subscription)
    await this.schedule()
    return new Response(null, {
      status: 101,
      webSocket: client,
      headers: { 'X-Famo-Sync-Account': account },
    })
  }

  async alarm() {
    const now = Date.now()
    this.close(({ expiresAt }) => expiresAt <= now, 'Session expired')
    await this.schedule()
  }

  private close(
    match: (subscription: Subscription) => boolean,
    reason: string,
  ): number {
    let closed = 0
    for (const socket of this.state.getWebSockets()) {
      const subscription = socket.deserializeAttachment() as Subscription
      if (subscription.closed || !match(subscription)) continue
      // Mark the socket so it is not counted or scheduled again while the
      // close handshake finishes.
      socket.serializeAttachment({ ...subscription, closed: true })
      try {
        socket.close(SESSION_CLOSED, reason)
      } catch {
        // Already closed.
      }
      closed++
    }
    return closed
  }

  /** Sets the alarm to the earliest expiry of an open subscription. */
  private async schedule() {
    const now = Date.now()
    let next = Infinity
    for (const socket of this.state.getWebSockets()) {
      const { expiresAt, closed } =
        socket.deserializeAttachment() as Subscription
      if (!closed && expiresAt > now && expiresAt < next) next = expiresAt
    }
    if (next < Number.MAX_SAFE_INTEGER) await this.state.storage.setAlarm(next)
    else await this.state.storage.deleteAlarm()
  }
}
