import assert from 'node:assert/strict'
import test from 'node:test'
import {
  countRows,
  expectJSON,
  fixture,
  startBearer,
  subscribe,
  taskOperation,
} from './harness.mjs'

const collections = {
  operation_id: 'collections',
  base_version: 0,
  projects: [{ id: 'home', name: 'Home', color: '#4F9D69', position: 0 }],
  boards: [
    { id: 'board', name: 'Board', icon: 'house', project_ids: ['home'] },
  ],
}

// Each account gets the shared fixture history (create, complete, delete),
// two batched tasks and a collection snapshot.
async function seed(call, prefix) {
  for (const operation of [fixture.create, fixture.complete, fixture.delete])
    assert.equal((await call('/api/sync/push', { operation })).status, 200)
  const batch = await call('/api/sync/push-batch', {
    operation: {
      operations: [
        taskOperation(`${prefix}-1`, 0),
        taskOperation(`${prefix}-2`, 0, { title: `${prefix} task` }),
      ],
    },
  })
  assert.equal(batch.status, 200)
  assert.equal(
    (await call('/api/sync/collections', { operation: collections })).status,
    200,
  )
}

async function startAccounts(t) {
  const started = await startBearer(t, {
    tokens: {
      alice: { accountID: 'account-alice', sessionID: 'alice-mac' },
      'alice-phone': { accountID: 'account-alice', sessionID: 'alice-phone' },
      bob: { accountID: 'account-bob', sessionID: 'bob-mac' },
    },
  })
  const alice = started.client('alice')
  const bob = started.client('bob')
  await seed(alice, 'alice')
  await seed(bob, 'bob')
  return { ...started, alice, bob }
}

const tables = [
  'sync_changes',
  'sync_tasks',
  'sync_collections',
  'sync_accounts',
]

function rows(db, account) {
  return Promise.all(
    tables.map((table) =>
      countRows(db, `SELECT 1 FROM ${table} WHERE account_id = ?`, account),
    ),
  )
}

test('export streams the documented format with only that account data', async (t) => {
  const { admin, bob } = await startAccounts(t)
  const before = Date.now()
  const exported = JSON.parse(await admin('export', 'account-alice'))
  assert.equal(exported.format, 'famo-sync-export')
  assert.equal(exported.version, 1)
  assert.equal(exported.account_id, 'account-alice')
  const at = Date.parse(exported.exported_at)
  assert.ok(at >= before - 1000 && at <= Date.now())
  assert.deepEqual(exported.collections, {
    version: 1,
    projects: collections.projects,
    boards: collections.boards,
  })
  // One entry per task with its current version, in task ID order, including
  // the retained deletion. Sequences are global, so Bob's writes interleave.
  assert.deepEqual(
    exported.tasks.map(({ task }) => [task.id, task.version, task.deleted_at]),
    [
      [fixture.create.task_id, 3, fixture.delete.task.deleted_at],
      ['alice-1', 1, null],
      ['alice-2', 1, null],
    ],
  )
  assert.deepEqual(exported.tasks[0].task, fixture.delete.task)
  assert.deepEqual(
    exported.tasks.map(({ sequence }) => sequence),
    [3, 4, 5],
  )
  assert.deepEqual(Object.keys(exported), [
    'format',
    'version',
    'account_id',
    'exported_at',
    'collections',
    'tasks',
  ])
  const bobs = JSON.parse(await admin('export', 'account-bob'))
  assert.deepEqual(
    bobs.tasks.map(({ task }) => task.title),
    [fixture.delete.task.title, fixture.create.task.title, 'bob task'],
  )
  assert.ok(bobs.tasks.every(({ sequence }) => sequence > 5))

  // An account without data exports an empty document.
  assert.deepEqual(
    { ...JSON.parse(await admin('export', 'nobody')), exported_at: null },
    {
      format: 'famo-sync-export',
      version: 1,
      account_id: 'nobody',
      exported_at: null,
      collections: { version: 0, projects: [], boards: [] },
      tasks: [],
    },
  )
  await assert.rejects(admin('export', 'not valid'), /Invalid sync account ID/)
  assert.equal((await bob('/api/sync/pull')).status, 200)
})

test('export pages through large accounts', async (t) => {
  const { admin, client } = await startBearer(t, {
    tokens: { alice: { accountID: 'account-alice' } },
  })
  const alice = client('alice')
  const ids = Array.from(
    { length: 1100 },
    (_, i) => `task-${String(i).padStart(4, '0')}`,
  )
  for (let i = 0; i < ids.length; i += 200) {
    const response = await alice('/api/sync/push-batch', {
      operation: {
        operations: ids.slice(i, i + 200).map((id) => taskOperation(id, 0)),
      },
    })
    assert.equal(response.status, 200)
  }
  const exported = JSON.parse(await admin('export', 'account-alice'))
  assert.deepEqual(
    exported.tasks.map(({ task }) => task.id),
    ids,
  )
})

test('deleteAll removes only that account and closes its subscriptions', async (t) => {
  const { admin, alice, bob, db, client } = await startAccounts(t)
  await subscribe(t, alice)
  await subscribe(t, bob)
  const bobBefore = await rows(db, 'account-bob')
  const bobExport = JSON.parse(await admin('export', 'account-bob'))

  assert.deepEqual(await admin('deleteAll', 'account-alice'), {
    done: true,
    // Three changes for the fixture task plus two batched tasks.
    deleted: { tasks: 3, changes: 5, collections: 1 },
  })
  assert.deepEqual(await rows(db, 'account-alice'), [0, 0, 0, 0])
  assert.deepEqual(await rows(db, 'account-bob'), bobBefore)
  assert.deepEqual(
    { ...JSON.parse(await admin('export', 'account-bob')), exported_at: null },
    { ...bobExport, exported_at: null },
  )
  // Alice's subscription was closed; Bob's is still open.
  assert.deepEqual(await admin('disconnect', 'account-alice'), { closed: 0 })
  assert.deepEqual(await admin('disconnect', 'account-bob'), { closed: 1 })

  // Deleting again is a no-op that still reports completion.
  assert.deepEqual(await admin('deleteAll', 'account-alice'), {
    done: true,
    deleted: { tasks: 0, changes: 0, collections: 0 },
  })
  await expectJSON(await client('alice')('/api/sync/pull'), 200, {
    changes: [],
    cursor: 0,
    has_more: false,
  })
  await assert.rejects(admin('deleteAll', '../bob'), /Invalid sync account ID/)
  await assert.rejects(
    admin('deleteAll', 'account-bob', { batchSize: 0 }),
    /Invalid delete options/,
  )
  assert.deepEqual(await rows(db, 'account-bob'), bobBefore)
})

test('deleteAll works in bounded rounds and resumes', async (t) => {
  const { admin, db } = await startAccounts(t)
  const options = { batchSize: 1, maxRounds: 2 }
  const first = await admin('deleteAll', 'account-alice', options)
  assert.deepEqual(first, {
    done: false,
    deleted: { tasks: 2, changes: 2, collections: 1 },
  })
  let result = first
  let calls = 1
  while (!result.done) {
    result = await admin('deleteAll', 'account-alice', options)
    calls++
    assert.ok(calls < 10)
  }
  assert.deepEqual(await rows(db, 'account-alice'), [0, 0, 0, 0])
  assert.notDeepEqual(await rows(db, 'account-bob'), [0, 0, 0, 0])
})

test('disconnect closes one session or every session of one account', async (t) => {
  const { admin, alice, bob, client } = await startAccounts(t)
  const phone = client('alice-phone')
  await subscribe(t, alice)
  await subscribe(t, phone)
  await subscribe(t, phone)
  await subscribe(t, bob)
  assert.deepEqual(await admin('disconnect', 'account-alice', 'alice-phone'), {
    closed: 2,
  })
  assert.deepEqual(await admin('disconnect', 'account-alice', 'bob-mac'), {
    closed: 0,
  })
  assert.deepEqual(await admin('disconnect', 'account-alice'), { closed: 1 })
  assert.deepEqual(await admin('disconnect', 'account-bob', 'bob-mac'), {
    closed: 1,
  })
  await assert.rejects(
    admin('disconnect', 'account-bob', 'not valid'),
    /Invalid session ID/,
  )
})

test('the admin entrypoint is not reachable over HTTP', async (t) => {
  const { alice, client, db } = await startAccounts(t)
  const before = await rows(db, 'account-alice')
  for (const path of [
    '/SyncAdmin',
    '/deleteAll',
    '/api/sync/admin',
    '/api/sync/deleteAll',
  ]) {
    for (const call of [alice, client(undefined)]) {
      const response = await call(path, {
        operation: { accountID: 'account-alice' },
      })
      assert.ok(
        [401, 404].includes(response.status),
        `${path}: ${response.status}`,
      )
    }
  }
  assert.deepEqual(await rows(db, 'account-alice'), before)
})
