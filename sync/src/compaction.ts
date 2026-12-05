import type { Retention } from './settings'

// Each pass is bounded so a large backlog spreads over several writes.
const COMPACTION_BATCH = 5000
// Older collection snapshots only serve operation-ID replays.
const KEPT_COLLECTION_VERSIONS = 50

/**
 * Compacts one account's history at most once per interval.
 *
 * - A change that is no longer the current version of its task is deleted
 *   after the change retention window. Clients that pull later still receive
 *   the current version, so they converge without the intermediate versions.
 * - A tombstone (current version with deleted_at) is purged after the
 *   tombstone retention window. compacted_through then records the highest
 *   purged sequence; a client whose cursor is below it must resync from 0.
 */
export async function compact(
  db: D1Database,
  accountID: string,
  retention: Retention,
  now = Math.floor(Date.now() / 1000),
): Promise<boolean> {
  const claimed = await db
    .prepare(
      `INSERT INTO sync_accounts (account_id, compacted_at) VALUES (?1, ?2)
       ON CONFLICT (account_id) DO UPDATE SET compacted_at = excluded.compacted_at
       WHERE compacted_at <= ?2 - ?3
       RETURNING account_id`,
    )
    .bind(accountID, now, retention.intervalSeconds)
    .first()
  if (!claimed) return false

  const changeCutoff = now - retention.changeSeconds
  const tombstoneCutoff = now - retention.tombstoneSeconds
  const purgedTombstones = `
    SELECT t.task_id, t.sequence FROM sync_tasks t
    JOIN sync_changes c ON c.sequence = t.sequence
    WHERE t.account_id = ?1 AND t.deleted = 1 AND c.created_at < ?2
    ORDER BY t.sequence LIMIT ${COMPACTION_BATCH}
  `
  await db.batch([
    // Raise the horizon before the tombstones disappear, in one transaction.
    db
      .prepare(
        `UPDATE sync_accounts SET compacted_through = max(compacted_through,
           COALESCE((SELECT max(sequence) FROM (${purgedTombstones})), 0))
         WHERE account_id = ?1`,
      )
      .bind(accountID, tombstoneCutoff),
    db
      .prepare(
        `DELETE FROM sync_tasks WHERE account_id = ?1 AND task_id IN (
           SELECT task_id FROM (${purgedTombstones}))`,
      )
      .bind(accountID, tombstoneCutoff),
    db
      .prepare(
        `DELETE FROM sync_changes WHERE sequence IN (
           SELECT c.sequence FROM sync_changes c
           WHERE c.account_id = ?1 AND c.created_at < ?2
             AND NOT EXISTS (
               SELECT 1 FROM sync_tasks t
               WHERE t.account_id = c.account_id AND t.task_id = c.task_id
                 AND t.sequence = c.sequence
             )
           LIMIT ${COMPACTION_BATCH})`,
      )
      .bind(accountID, changeCutoff),
    db
      .prepare(
        `DELETE FROM sync_collections WHERE account_id = ?1 AND version <= (
           SELECT max(version) FROM sync_collections WHERE account_id = ?1
         ) - ${KEPT_COLLECTION_VERSIONS}`,
      )
      .bind(accountID),
  ])
  return true
}
