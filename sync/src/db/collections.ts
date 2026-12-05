import type { Collections, CollectionsOperation } from '../collections'
import type { Statements } from './statements'

interface CollectionRow {
  version: number
  document: string
}

export function snapshot(row: CollectionRow | null) {
  if (!row) return { version: 0, projects: [], boards: [] }
  return { version: row.version, ...(JSON.parse(row.document) as Collections) }
}

function latest(s: Statements) {
  return s.prepare(
    `SELECT version, document FROM sync_collections
     WHERE account_id = ?1 ORDER BY version DESC LIMIT 1`,
  )
}

export async function getCollections(s: Statements) {
  return snapshot(await latest(s).first<CollectionRow>())
}

export async function pushCollections(
  s: Statements,
  operation: CollectionsOperation,
) {
  const {
    operation_id: operationID,
    base_version: baseVersion,
    projects,
    boards,
  } = operation
  const document = JSON.stringify({ projects, boards })
  const version = baseVersion + 1
  // The same immutable row records the accepted snapshot and its receipt.
  // D1 executes the guarded write and both reads in one transaction.
  const [, receipts, current] = await s.batch<CollectionRow>([
    s.prepare(
      `INSERT INTO sync_collections (account_id, version, operation_id, document)
       SELECT ?1, ?2, ?3, ?4
       WHERE NOT EXISTS (
         SELECT 1 FROM sync_collections WHERE account_id = ?1 AND operation_id = ?3
       ) AND COALESCE((
         SELECT MAX(version) FROM sync_collections WHERE account_id = ?1
       ), 0) = ?5`,
      version,
      operationID,
      document,
      baseVersion,
    ),
    s.prepare(
      `SELECT version, document FROM sync_collections
       WHERE account_id = ?1 AND operation_id = ?2`,
      operationID,
    ),
    latest(s),
  ])
  const receipt = receipts.results[0]
  if (receipt) {
    if (receipt.version !== version || receipt.document !== document) {
      return {
        status: 400,
        body: { error: 'Operation ID already used' },
      } as const
    }
    return { status: 200, body: snapshot(receipt) } as const
  }
  return {
    status: 409,
    body: { current: snapshot(current.results[0] ?? null) },
  } as const
}
