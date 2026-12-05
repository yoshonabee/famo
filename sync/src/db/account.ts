import type { Change } from '../protocol'
import type { Statements } from './statements'
import { toChange } from './tasks'
import type { DocumentRow } from './tasks'

const EXPORT_PAGE_ROWS = 500
const EXPORT_PAGE_BYTES = 4 * 1024 * 1024

export interface DeletedRows {
  tasks: number
  changes: number
  collections: number
}

/**
 * Deletes up to `limit` rows from each table in one transaction. Task rows go
 * first so the current changes they reference can follow in the same round.
 * Returns how many rows each table lost.
 */
export async function deleteRound(
  s: Statements,
  limit: number,
): Promise<DeletedRows> {
  const [tasks, changes, collections] = await s.batch([
    s.prepare(
      `DELETE FROM sync_tasks WHERE account_id = ?1 AND task_id IN (
         SELECT task_id FROM sync_tasks WHERE account_id = ?1 LIMIT ?2)
       RETURNING 1`,
      limit,
    ),
    s.prepare(
      `DELETE FROM sync_changes WHERE sequence IN (
         SELECT c.sequence FROM sync_changes c
         WHERE c.account_id = ?1 AND NOT EXISTS (
           SELECT 1 FROM sync_tasks t
           WHERE t.account_id = ?1 AND t.task_id = c.task_id
             AND t.sequence = c.sequence
         )
         ORDER BY c.sequence LIMIT ?2)
       RETURNING 1`,
      limit,
    ),
    s.prepare(
      `DELETE FROM sync_collections WHERE account_id = ?1 AND version IN (
         SELECT version FROM sync_collections WHERE account_id = ?1 LIMIT ?2)
       RETURNING 1`,
      limit,
    ),
  ])
  // RETURNING counts this table's rows; meta.changes would include the rows
  // that the counter triggers update.
  return {
    tasks: tasks.results.length,
    changes: changes.results.length,
    collections: collections.results.length,
  }
}

/** Removes the account's counters once no stored rows remain. */
export async function deleteAccountRow(s: Statements): Promise<boolean> {
  const result = await s
    .prepare(
      `DELETE FROM sync_accounts WHERE account_id = ?1
         AND NOT EXISTS (SELECT 1 FROM sync_changes WHERE account_id = ?1)
         AND NOT EXISTS (SELECT 1 FROM sync_collections WHERE account_id = ?1)`,
    )
    .run()
  const remaining = await s
    .prepare(
      `SELECT EXISTS (SELECT 1 FROM sync_changes WHERE account_id = ?1)
         OR EXISTS (SELECT 1 FROM sync_collections WHERE account_id = ?1)
         OR EXISTS (SELECT 1 FROM sync_accounts WHERE account_id = ?1) AS remaining`,
    )
    .first<{ remaining: number }>()
  return result.success && !remaining?.remaining
}

/**
 * Reads the current change of each task, including retained deletions, in
 * task ID order after `after`. A page holds at most 500 tasks and 4 MiB of
 * task documents, but always at least one task.
 */
export async function exportPage(
  s: Statements,
  after: string,
): Promise<{ changes: Change[]; last: string | null }> {
  const { results } = await s
    .prepare(
      `
      WITH candidates AS (
        SELECT t.task_id, t.sequence,
          length(CAST(c.document AS BLOB)) AS document_bytes
        FROM sync_tasks t JOIN sync_changes c ON c.sequence = t.sequence
        WHERE t.account_id = ?1 AND t.task_id > ?2
        ORDER BY t.task_id LIMIT ?3
      ), sized AS (
        SELECT task_id, sequence,
          row_number() OVER (ORDER BY task_id) AS row_number,
          sum(document_bytes) OVER (ORDER BY task_id) AS cumulative_bytes
        FROM candidates
      )
      SELECT c.sequence, c.document, sized.task_id
      FROM sized JOIN sync_changes c ON c.sequence = sized.sequence
      WHERE c.account_id = ?1
        AND (sized.row_number = 1 OR sized.cumulative_bytes <= ?4)
      ORDER BY sized.task_id
    `,
      after,
      EXPORT_PAGE_ROWS,
      EXPORT_PAGE_BYTES,
    )
    .all<DocumentRow & { task_id: string }>()
  return {
    changes: results.map(toChange),
    last: results.at(-1)?.task_id ?? null,
  }
}
