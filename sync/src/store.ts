import { quotaExceeded } from './limits'
import type { Change, Operation } from './protocol'
import { MAX_BATCH_BYTES } from './protocol'
import type { Quotas } from './settings'

interface DocumentRow {
  sequence: number
  document: string
}

export const DEFAULT_PULL_LIMIT = 20
export const MAX_PULL_LIMIT = 1000
const PAGE_BYTES = 4 * 1024 * 1024

export async function pull(
  db: D1Database,
  accountID: string,
  after: number,
  limit: number,
) {
  const [page, account] = await db.batch<
    DocumentRow & { candidate_count: number; compacted_through: number }
  >([
    db
      .prepare(
        `
    WITH candidates AS (
      SELECT sequence, length(CAST(document AS BLOB)) AS document_bytes
      FROM sync_changes
      WHERE account_id = ? AND sequence > ?
      ORDER BY sequence LIMIT ?
    ), sized AS (
      SELECT sequence, count(*) OVER () AS candidate_count,
        row_number() OVER (ORDER BY sequence) AS row_number,
        sum(document_bytes) OVER (ORDER BY sequence) AS cumulative_bytes
      FROM candidates
    ), page AS (
      SELECT sequence, candidate_count FROM sized
      WHERE row_number <= ? AND cumulative_bytes <= ?
    )
    SELECT changes.sequence, changes.document, page.candidate_count
    FROM page JOIN sync_changes changes ON changes.sequence = page.sequence
    ORDER BY changes.sequence
  `,
      )
      .bind(accountID, after, limit + 1, limit, PAGE_BYTES),
    db
      .prepare(
        'SELECT compacted_through FROM sync_accounts WHERE account_id = ?',
      )
      .bind(accountID),
  ])
  // A purged tombstone may lie between the client's cursor and the horizon.
  // Only a full download from cursor 0 can reconcile such a client.
  const horizon = account.results[0]?.compacted_through ?? 0
  if (after > 0 && after < horizon)
    return {
      status: 410,
      body: {
        error: 'Cursor is older than the compaction horizon',
        code: 'resync_required',
        horizon,
      },
    } as const
  const results = page.results
  const changes = results.map(toChange)
  return {
    status: 200,
    body: {
      changes,
      cursor: changes.at(-1)?.sequence ?? after,
      has_more: (results[0]?.candidate_count ?? 0) > results.length,
    },
  } as const
}

export async function push(
  db: D1Database,
  accountID: string,
  operation: Operation,
  quotas: Quotas,
) {
  const {
    operation_id: operationID,
    task_id: taskID,
    base_version: baseVersion,
    task,
  } = operation
  const document = JSON.stringify(task)

  // D1 runs the whole batch in one transaction. The guarded INSERT claims the
  // operation ID and records the change, and the trigger updates its current
  // version in the same statement. Every outcome is read in that transaction.
  // Deletions are always accepted so an account over its quota can shrink.
  const deletion = task.deleted_at === null ? 0 : 1
  const [, receipt, current, usage] = await db.batch<
    DocumentRow & AccountUsage
  >([
    db
      .prepare(
        `
      INSERT INTO sync_changes (account_id, operation_id, task_id, version, document, created_at)
      SELECT ?1, ?2, ?3, ?4, ?5, unixepoch()
      WHERE NOT EXISTS (
          SELECT 1 FROM sync_changes WHERE account_id = ?1 AND operation_id = ?2
      ) AND COALESCE((
          SELECT version FROM sync_tasks WHERE account_id = ?1 AND task_id = ?3
      ), 0) = ?6
      AND (?7 = 1 OR ?8 = 0 OR COALESCE((
          SELECT deleted FROM sync_tasks WHERE account_id = ?1 AND task_id = ?3
      ), 1) = 0 OR COALESCE((
          SELECT live_tasks FROM sync_accounts WHERE account_id = ?1
      ), 0) < ?8)
      AND (?7 = 1 OR ?9 = 0 OR COALESCE((
          SELECT stored_bytes FROM sync_accounts WHERE account_id = ?1
      ), 0) + length(CAST(?5 AS BLOB)) <= ?9)
    `,
      )
      .bind(
        accountID,
        operationID,
        taskID,
        task.version,
        document,
        baseVersion,
        deletion,
        quotas.tasks,
        quotas.storedBytes,
      ),
    db
      .prepare(
        `
      SELECT sequence, document FROM sync_changes WHERE account_id = ? AND operation_id = ?
    `,
      )
      .bind(accountID, operationID),
    db
      .prepare(
        `
      SELECT c.sequence, c.document FROM sync_tasks t JOIN sync_changes c USING (sequence)
      WHERE t.account_id = ? AND t.task_id = ?
    `,
      )
      .bind(accountID, taskID),
    accountUsage(db, accountID),
  ])
  const previous = receipt.results[0]
  if (previous) {
    if (previous.document !== document)
      return {
        status: 400,
        body: { error: 'Operation ID already used' },
      } as const
    return { status: 200, body: { change: toChange(previous) } } as const
  }
  const latest = current.results[0]
  if ((latest ? toChange(latest).task.version : 0) === baseVersion) {
    // The version matched, so the guarded insert was declined by a quota.
    const { stored_bytes: storedBytes = 0 } = usage.results[0] ?? {}
    return {
      status: 422,
      body:
        quotas.storedBytes > 0 &&
        storedBytes + new TextEncoder().encode(document).length >
          quotas.storedBytes
          ? quotaExceeded('stored_bytes', quotas.storedBytes)
          : quotaExceeded('tasks', quotas.tasks),
    } as const
  }
  return {
    status: 409,
    body: { current: latest ? toChange(latest).task : null },
  } as const
}

const batchInput = `
  SELECT CAST(key AS INTEGER) AS ordinal,
    json_extract(value, '$.operation_id') AS operation_id,
    json_extract(value, '$.task_id') AS task_id,
    json_extract(value, '$.base_version') AS base_version,
    json_extract(value, '$.task.version') AS version,
    json_extract(value, '$.task') AS document
  FROM json_each(?2)
`

interface AccountUsage {
  live_tasks: number
  stored_bytes: number
}

interface BatchCheck extends AccountUsage {
  blocked: number
  new_live: number
  new_bytes: number
}

function accountUsage(db: D1Database, accountID: string) {
  return db
    .prepare(
      'SELECT live_tasks, stored_bytes FROM sync_accounts WHERE account_id = ?',
    )
    .bind(accountID)
}

// blocked counts version mismatches and operation IDs that already exist.
// new_live is the net change in live tasks; new_bytes excludes deletions so an
// account over its quota can still remove tasks.
const batchCheck = `
  checks AS MATERIALIZED (
    SELECT
      (SELECT count(*) FROM incoming i
        LEFT JOIN sync_tasks t ON t.account_id = ?1 AND t.task_id = i.task_id
        LEFT JOIN sync_changes c ON c.account_id = ?1 AND c.operation_id = i.operation_id
        WHERE COALESCE(t.version, 0) <> i.base_version OR c.sequence IS NOT NULL
      ) AS blocked,
      (SELECT COALESCE(sum(
          (json_extract(i.document, '$.deleted_at') IS NULL)
          - (COALESCE(t.deleted, 1) = 0)), 0)
        FROM incoming i
        LEFT JOIN sync_tasks t ON t.account_id = ?1 AND t.task_id = i.task_id
      ) AS new_live,
      (SELECT COALESCE(sum(length(CAST(i.document AS BLOB))), 0) FROM incoming i
        WHERE json_extract(i.document, '$.deleted_at') IS NULL
      ) AS new_bytes,
      COALESCE((SELECT live_tasks FROM sync_accounts WHERE account_id = ?1), 0) AS live_tasks,
      COALESCE((SELECT stored_bytes FROM sync_accounts WHERE account_id = ?1), 0) AS stored_bytes
  )
`

export async function pushBatch(
  db: D1Database,
  accountID: string,
  operations: Operation[],
  quotas: Quotas,
) {
  const input = JSON.stringify(operations)
  if (new TextEncoder().encode(input).length > MAX_BATCH_BYTES)
    return {
      status: 413,
      body: { error: 'Batch is too large to sync' },
    } as const

  // Materialize the checked rows before the publish trigger updates any task.
  // A single JSON input keeps the parameter count constant for large selections.
  const [, receipts, checks] = await db.batch<
    DocumentRow & { matches: number } & BatchCheck
  >([
    db
      .prepare(
        `
      WITH incoming AS MATERIALIZED (${batchInput}), ${batchCheck},
      eligible AS MATERIALIZED (
        SELECT * FROM incoming WHERE (SELECT blocked = 0 AND
          (?3 = 0 OR new_live <= 0 OR live_tasks + new_live <= ?3) AND
          (?4 = 0 OR new_bytes = 0 OR stored_bytes + new_bytes <= ?4)
          FROM checks)
      )
      INSERT INTO sync_changes (account_id, operation_id, task_id, version, document, created_at)
      SELECT ?1, operation_id, task_id, version, document, unixepoch()
      FROM eligible ORDER BY ordinal
    `,
      )
      .bind(accountID, input, quotas.tasks, quotas.storedBytes),
    db
      .prepare(
        `
      WITH incoming AS (${batchInput})
      SELECT c.sequence, c.document, c.document = i.document AS matches
      FROM incoming i
      JOIN sync_changes c ON c.account_id = ?1 AND c.operation_id = i.operation_id
      ORDER BY i.ordinal
    `,
      )
      .bind(accountID, input),
    db
      .prepare(
        `WITH incoming AS MATERIALIZED (${batchInput}), ${batchCheck}
         SELECT * FROM checks`,
      )
      .bind(accountID, input),
  ])
  if (receipts.results.some(({ matches }) => !matches))
    return {
      status: 400,
      body: { error: 'Operation ID already used' },
    } as const
  const check = checks.results[0]
  if (receipts.results.length === 0 && check && check.blocked === 0) {
    // Nothing conflicted, so a quota declined the batch.
    return {
      status: 422,
      body:
        quotas.storedBytes > 0 &&
        check.new_bytes > 0 &&
        check.stored_bytes + check.new_bytes > quotas.storedBytes
          ? quotaExceeded('stored_bytes', quotas.storedBytes)
          : quotaExceeded('tasks', quotas.tasks),
    } as const
  }
  if (receipts.results.length !== operations.length)
    return { status: 409, body: { error: 'Version conflict' } } as const
  return {
    status: 200,
    body: { changes: receipts.results.map(toChange) },
  } as const
}

function toChange(row: DocumentRow): Change {
  return {
    sequence: row.sequence,
    task: JSON.parse(row.document) as Change['task'],
  }
}
