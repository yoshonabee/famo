import type { CollectionsOperation } from '../collections'
import type { Operation } from '../protocol'
import type { Quotas, Retention } from '../settings'
import { deleteAccountRow, deleteRound, exportPage } from './account'
import type { DeletedRows } from './account'
import { getCollections, pushCollections } from './collections'
import { compact } from './compaction'
import { Statements } from './statements'
import { pull, push, pushBatch } from './tasks'

export { DEFAULT_PULL_LIMIT, MAX_PULL_LIMIT } from './tasks'
export type { DeletedRows } from './account'

export interface DatabaseBindings {
  DB: D1Database
}

/**
 * Data access for one account. Request handlers and the admin entrypoint
 * only receive this object, never the D1 binding, and every statement it
 * runs is bound to its account.
 */
export class AccountScope {
  readonly #s: Statements

  constructor(db: D1Database, accountID: string) {
    this.#s = new Statements(db, accountID)
  }

  get accountID() {
    return this.#s.accountID
  }

  pull(after: number, limit: number) {
    return pull(this.#s, after, limit)
  }

  push(operation: Operation, quotas: Quotas) {
    return push(this.#s, operation, quotas)
  }

  pushBatch(operations: Operation[], quotas: Quotas) {
    return pushBatch(this.#s, operations, quotas)
  }

  collections() {
    return getCollections(this.#s)
  }

  pushCollections(operation: CollectionsOperation) {
    return pushCollections(this.#s, operation)
  }

  compact(retention: Retention, now?: number) {
    return compact(this.#s, retention, now)
  }

  /**
   * Deletes every stored row of the account in bounded rounds. Returns done
   * false when `maxRounds` ran out first; calling again continues.
   */
  async deleteAll({ batchSize = 1000, maxRounds = 25 } = {}): Promise<{
    done: boolean
    deleted: DeletedRows
  }> {
    const deleted: DeletedRows = { tasks: 0, changes: 0, collections: 0 }
    for (let round = 0; round < maxRounds; round++) {
      const result = await deleteRound(this.#s, batchSize)
      deleted.tasks += result.tasks
      deleted.changes += result.changes
      deleted.collections += result.collections
      if (
        result.tasks < batchSize &&
        result.changes < batchSize &&
        result.collections < batchSize
      )
        return { done: await deleteAccountRow(this.#s), deleted }
    }
    return { done: false, deleted }
  }

  exportPage(after: string) {
    return exportPage(this.#s, after)
  }
}

export function openAccount(env: DatabaseBindings, accountID: string) {
  return new AccountScope(env.DB, accountID)
}
