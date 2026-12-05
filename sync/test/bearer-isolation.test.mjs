import assert from 'node:assert/strict'
import test from 'node:test'
import {
  expectJSON,
  fixture,
  startBearer,
  subscribe,
  taskOperation,
} from './harness.mjs'

// Bearer-mode counterpart of isolation.test.mjs: one deployment serves both
// accounts, and the token verifier decides which account a request belongs
// to. Every check exercises account scoping in queries and subscriptions.
async function startAccounts(t) {
  const started = await startBearer(t, {
    tokens: {
      alice: { accountID: 'account-alice', sessionID: 'alice-mac' },
      bob: { accountID: 'account-bob', sessionID: 'bob-mac' },
    },
  })
  return {
    ...started,
    alice: started.client('alice'),
    bob: started.client('bob'),
  }
}

const bobCollections = {
  operation_id: 'bob-collections',
  base_version: 0,
  projects: [{ id: 'home', name: 'Home', color: '#4F9D69', position: 0 }],
  boards: [],
}

async function seedBob(bob) {
  for (const operation of [fixture.create, fixture.complete])
    assert.equal((await bob('/api/sync/push', { operation })).status, 200)
  const batch = await bob('/api/sync/push-batch', {
    operation: {
      operations: [taskOperation('bob-1', 0), taskOperation('bob-2', 0)],
    },
  })
  assert.equal(batch.status, 200)
  assert.equal(
    (await bob('/api/sync/collections', { operation: bobCollections })).status,
    200,
  )
}

async function bobUnchanged(bob) {
  const pulled = await (await bob('/api/sync/pull?after=0')).json()
  assert.deepEqual(
    pulled.changes.map(({ sequence, task }) => [
      sequence,
      task.id,
      task.version,
    ]),
    [
      [1, fixture.create.task_id, 1],
      [2, fixture.create.task_id, 2],
      [3, 'bob-1', 1],
      [4, 'bob-2', 1],
    ],
  )
  assert.deepEqual(pulled.changes[1].task, fixture.complete.task)
  await expectJSON(await bob('/api/sync/collections'), 200, {
    version: 1,
    projects: bobCollections.projects,
    boards: [],
  })
}

test('bearer: another account cannot read data through cursors or collection reads', async (t) => {
  const { alice, bob } = await startAccounts(t)
  await seedBob(bob)
  for (const after of [0, 1, 2, 3]) {
    await expectJSON(await alice(`/api/sync/pull?after=${after}`), 200, {
      changes: [],
      cursor: after,
      has_more: false,
    })
  }
  await expectJSON(await alice('/api/sync/collections'), 200, {
    version: 0,
    projects: [],
    boards: [],
  })
  // The account header only confirms the account; it cannot select another.
  assert.equal(
    (
      await alice('/api/sync/pull', {
        headers: { 'X-Famo-Sync-Account': 'account-bob' },
      })
    ).status,
    403,
  )
  await bobUnchanged(bob)
})

test('bearer: another account cannot modify data with task IDs, versions or operation IDs', async (t) => {
  const { alice, bob, db } = await startAccounts(t)
  await seedBob(bob)

  await expectJSON(
    await alice('/api/sync/push', {
      operation: { ...fixture.complete, operation_id: 'alice-edit' },
    }),
    409,
    { current: null },
  )
  await expectJSON(
    await alice('/api/sync/push-batch', {
      operation: {
        operations: [
          taskOperation('bob-1', 1, { title: 'Overwrite' }),
          taskOperation('bob-2', 1, { title: 'Overwrite' }),
        ],
      },
    }),
    409,
    { error: 'Version conflict' },
  )

  const replay = await alice('/api/sync/push', { operation: fixture.create })
  assert.equal(replay.status, 200)
  assert.equal((await replay.json()).change.sequence, 5)
  const replayBatch = await alice('/api/sync/push-batch', {
    operation: {
      operations: [taskOperation('bob-1', 0), taskOperation('bob-2', 0)],
    },
  })
  assert.equal(replayBatch.status, 200)
  assert.deepEqual(
    (await replayBatch.json()).changes.map(({ sequence }) => sequence),
    [6, 7],
  )

  await expectJSON(
    await alice('/api/sync/collections', {
      operation: { ...bobCollections, operation_id: 'alice', base_version: 1 },
    }),
    409,
    { current: { version: 0, projects: [], boards: [] } },
  )
  await expectJSON(
    await alice('/api/sync/collections', {
      operation: { ...bobCollections, projects: [] },
    }),
    200,
    { version: 1, projects: [], boards: [] },
  )

  await bobUnchanged(bob)
  const counts = await db
    .prepare(
      'SELECT account_id, live_tasks FROM sync_accounts ORDER BY account_id',
    )
    .all()
  assert.deepEqual(counts.results, [
    { account_id: 'account-alice', live_tasks: 3 },
    { account_id: 'account-bob', live_tasks: 3 },
  ])
})

test(
  'bearer: WebSocket subscriptions only receive their own account events',
  { timeout: 5000 },
  async (t) => {
    const { alice, bob } = await startAccounts(t)
    const aliceEvents = (await subscribe(t, alice)).messages
    const bobEvents = (await subscribe(t, bob)).messages
    const settle = () => new Promise((resolve) => setTimeout(resolve, 300))

    assert.equal(
      (await bob('/api/sync/push', { operation: fixture.create })).status,
      200,
    )
    await settle()
    assert.deepEqual(bobEvents, [{ type: 'tasks', sequence: 1 }])
    assert.deepEqual(aliceEvents, [])

    const crossed = await alice('/api/sync/events', {
      headers: { Upgrade: 'websocket', 'X-Famo-Sync-Account': 'account-bob' },
    })
    assert.equal(crossed.status, 403)

    assert.equal(
      (await alice('/api/sync/collections', { operation: bobCollections }))
        .status,
      200,
    )
    await settle()
    assert.deepEqual(aliceEvents, [{ type: 'collections', version: 1 }])
    assert.deepEqual(bobEvents, [{ type: 'tasks', sequence: 1 }])
  },
)
