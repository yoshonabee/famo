import { WorkerEntrypoint } from 'cloudflare:workers'
import { openAccount } from './db'
import type { DatabaseBindings, DeletedRows } from './db'
import { isID } from './protocol'

export interface AdminBindings extends DatabaseBindings {
  SYNC_EVENTS?: DurableObjectNamespace
}

export const EXPORT_FORMAT = 'famo-sync-export'
export const EXPORT_VERSION = 1

/** Rows deleted per table per round, and rounds per call. */
export interface DeleteOptions {
  batchSize?: number
  maxRounds?: number
}

function isCount(value: unknown, max: number): value is number {
  return (
    Number.isSafeInteger(value) &&
    (value as number) >= 1 &&
    (value as number) <= max
  )
}

function account(accountID: unknown): string {
  if (!isID(accountID)) throw new TypeError('Invalid sync account ID')
  return accountID
}

/**
 * Administrative RPC entrypoint for another Worker bound to this one through
 * a Service Binding with `entrypoint: "SyncAdmin"`. It has no fetch handler
 * and no route, so it cannot be reached over HTTP.
 */
export class SyncAdmin extends WorkerEntrypoint<AdminBindings> {
  /**
   * Closes the account's WebSocket subscriptions: one session's when
   * `sessionID` is given, otherwise all of them.
   */
  async disconnect(
    accountID: string,
    sessionID?: string,
  ): Promise<{ closed: number }> {
    const id = account(accountID)
    if (sessionID !== undefined && !isID(sessionID))
      throw new TypeError('Invalid session ID')
    const events = this.env.SYNC_EVENTS
    if (!events) return { closed: 0 }
    const response = await events
      .getByName(id)
      .fetch('https://events.internal/disconnect', {
        method: 'POST',
        body: JSON.stringify(sessionID === undefined ? {} : { sessionID }),
      })
    if (!response.ok) throw new Error('Could not disconnect sync sessions')
    return (await response.json()) as { closed: number }
  }

  /**
   * Deletes every task change, task, collection snapshot and counter stored
   * for the account, after closing its subscriptions. Work is bounded per
   * call; repeat while `done` is false. Stop issuing credentials for the
   * account first, or new writes can recreate data.
   */
  async deleteAll(
    accountID: string,
    { batchSize = 1000, maxRounds = 25 }: DeleteOptions = {},
  ): Promise<{ done: boolean; deleted: DeletedRows }> {
    const id = account(accountID)
    if (!isCount(batchSize, 10_000) || !isCount(maxRounds, 1000))
      throw new TypeError('Invalid delete options')
    await this.disconnect(id)
    return openAccount(this.env, id).deleteAll({ batchSize, maxRounds })
  }

  /**
   * Streams the account's data as a `famo-sync-export` version 1 JSON
   * document (see docs/sync.md). Read it with `new Response(stream).json()`
   * or pipe it to storage.
   */
  export(accountID: string): ReadableStream<Uint8Array> {
    const scope = openAccount(this.env, account(accountID))
    const encoder = new TextEncoder()
    let after: string | null = null
    let first = true

    return new ReadableStream<Uint8Array>({
      async pull(controller) {
        try {
          if (after === null) {
            const collections = await scope.collections()
            const header = JSON.stringify({
              format: EXPORT_FORMAT,
              version: EXPORT_VERSION,
              account_id: scope.accountID,
              exported_at: new Date().toISOString(),
              collections,
            })
            controller.enqueue(
              encoder.encode(`${header.slice(0, -1)},"tasks":[`),
            )
            after = ''
            return
          }
          const page = await scope.exportPage(after)
          if (page.last === null) {
            controller.enqueue(encoder.encode(']}\n'))
            controller.close()
            return
          }
          const items = page.changes.map((change) => JSON.stringify(change))
          controller.enqueue(
            encoder.encode((first ? '' : ',') + items.join(',')),
          )
          first = false
          after = page.last
        } catch (error) {
          console.error('Famo sync export failed')
          controller.error(error)
        }
      },
    })
  }
}
