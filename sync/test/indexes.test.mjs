import assert from 'node:assert/strict'
import test from 'node:test'
import { localToken, migrations, start } from './harness.mjs'

const local = { LOCAL_SYNC_TOKEN: localToken }

// When a change row is deleted (compaction, SyncAdmin.deleteAll), SQLite
// enforces the sync_tasks.sequence foreign key by looking up child rows the
// same way as this query.
const childLookup =
  'EXPLAIN QUERY PLAN SELECT rowid FROM sync_tasks WHERE sequence = ?1'

async function plan(db, sql, ...params) {
  const { results } = await db
    .prepare(sql)
    .bind(...params)
    .all()
  return results.map(({ detail }) => detail).join('\n')
}

test('sync_tasks.sequence references sync_changes', async (t) => {
  const { db } = await start(t, { bindings: local })
  const { results } = await db
    .prepare("SELECT * FROM pragma_foreign_key_list('sync_tasks')")
    .all()
  assert.deepEqual(
    results.map(({ table, from, to }) => ({ table, from, to })),
    [{ table: 'sync_changes', from: 'sequence', to: 'sequence' }],
  )
})

test('deleting a change checks its task reference through an index', async (t) => {
  const before = await start(t, { bindings: local }, migrations.length - 1)
  assert.match(await plan(before.db, childLookup, 1), /SCAN sync_tasks/)

  const { db } = await start(t, { bindings: local })
  const indexed = await plan(db, childLookup, 1)
  assert.match(indexed, /USING (COVERING )?INDEX sync_tasks_sequence/)
  assert.doesNotMatch(indexed, /SCAN sync_tasks/)
})

test('compaction and account deletion plans use indexes', async (t) => {
  const { db } = await start(t, { bindings: local })
  // The change deletes in compaction and deleteAll find superseded changes
  // through an account index, check current tasks by primary key, and run
  // the foreign key check on the sequence index.
  for (const sql of [
    `EXPLAIN QUERY PLAN DELETE FROM sync_changes WHERE sequence IN (
       SELECT c.sequence FROM sync_changes c
       WHERE c.account_id = ?1 AND c.created_at < ?2
         AND NOT EXISTS (
           SELECT 1 FROM sync_tasks t
           WHERE t.account_id = c.account_id AND t.task_id = c.task_id
             AND t.sequence = c.sequence
         )
       LIMIT 5000)`,
    `EXPLAIN QUERY PLAN DELETE FROM sync_changes WHERE sequence IN (
       SELECT c.sequence FROM sync_changes c
       WHERE c.account_id = ?1 AND NOT EXISTS (
         SELECT 1 FROM sync_tasks t
         WHERE t.account_id = ?1 AND t.task_id = c.task_id
           AND t.sequence = c.sequence
       )
       ORDER BY c.sequence LIMIT ?2)`,
  ]) {
    const detail = await plan(db, sql, 'account', 0)
    assert.match(
      detail,
      /SEARCH sync_tasks USING COVERING INDEX sync_tasks_sequence/,
      detail,
    )
    assert.doesNotMatch(detail, /SCAN (sync_tasks|t)\b/, detail)
    assert.doesNotMatch(detail, /SCAN (sync_changes|c)\b(?! USING)/, detail)
  }
})
