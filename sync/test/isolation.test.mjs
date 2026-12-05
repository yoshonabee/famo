import assert from 'node:assert/strict'
import test from 'node:test'
import { convertV4MiniflareOptions, Miniflare } from 'miniflare'
import {
  accessIssuer,
  expectJSON,
  fixture,
  migrate,
  script,
  taskOperation,
} from './harness.mjs'

// Two deployments for different accounts share one D1 database and one
// Durable Object namespace, so every isolation check exercises the account
// scoping in queries and subscriptions rather than separate storage.
async function startAccounts(t) {
  const access = await accessIssuer()
  const names = ['alice', 'bob']
  const mf = new Miniflare(
    convertV4MiniflareOptions({
      workers: names.map((name, index) => ({
        name,
        script,
        modules: true,
        compatibilityDate: '2026-11-01',
        routes: [`${name}.example.com/*`],
        bindings: {
          ACCESS_HOST: `${name}.example.com`,
          ACCESS_ISSUER: access.issuer,
          ACCESS_AUDIENCE: `aud-${name}`,
          ACCESS_EMAIL: `${name}@example.com`,
          ACCESS_SERVICE_CLIENT_ID: `${name}.access`,
          ACCESS_ACCOUNT_ID: `account-${name}`,
        },
        d1Databases: { DB: 'shared-sync' },
        durableObjects: {
          SYNC_EVENTS:
            index === 0
              ? { className: 'SyncEvents', useSQLite: true }
              : { className: 'SyncEvents', scriptName: names[0] },
        },
        outboundService: access.certs,
      })),
    }),
  )
  t.after(() => mf.dispose())
  const db = await mf.getD1Database('DB', names[0])
  await migrate(db)
  const client = async (name) => {
    const jwt = await access.token(
      { common_name: `${name}.access` },
      `aud-${name}`,
    )
    const call = (
      path,
      { operation, headers, host = name, token = jwt } = {},
    ) =>
      mf.dispatchFetch(`https://${host}.example.com${path}`, {
        method: operation ? 'POST' : 'GET',
        body: operation ? JSON.stringify(operation) : undefined,
        headers: {
          'Cf-Access-Jwt-Assertion': token,
          ...(operation ? { 'Content-Type': 'application/json' } : {}),
          ...headers,
        },
      })
    return { jwt, call }
  }
  return { db, alice: await client('alice'), bob: await client('bob') }
}

const bobCollections = {
  operation_id: 'bob-collections',
  base_version: 0,
  projects: [{ id: 'home', name: 'Home', color: '#4F9D69', position: 0 }],
  boards: [],
}

async function seedBob(bob) {
  for (const operation of [fixture.create, fixture.complete])
    assert.equal((await bob.call('/api/sync/push', { operation })).status, 200)
  const batch = await bob.call('/api/sync/push-batch', {
    operation: {
      operations: [taskOperation('bob-1', 0), taskOperation('bob-2', 0)],
    },
  })
  assert.equal(batch.status, 200)
  assert.equal(
    (await bob.call('/api/sync/collections', { operation: bobCollections }))
      .status,
    200,
  )
}

async function bobUnchanged(bob) {
  const pulled = await (await bob.call('/api/sync/pull?after=0')).json()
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
  await expectJSON(await bob.call('/api/sync/collections'), 200, {
    version: 1,
    projects: bobCollections.projects,
    boards: [],
  })
}

test('another account cannot read data through cursors or collection reads', async (t) => {
  const { alice, bob } = await startAccounts(t)
  await seedBob(bob)
  for (const after of [0, 1, 2, 3]) {
    await expectJSON(await alice.call(`/api/sync/pull?after=${after}`), 200, {
      changes: [],
      cursor: after,
      has_more: false,
    })
  }
  await expectJSON(await alice.call('/api/sync/collections'), 200, {
    version: 0,
    projects: [],
    boards: [],
  })
  // Credentials and account headers do not cross deployments.
  assert.equal(
    (await alice.call('/api/sync/pull', { host: 'bob' })).status,
    403,
  )
  assert.equal(
    (
      await alice.call('/api/sync/pull', {
        headers: { 'X-Famo-Sync-Account': 'account-bob' },
      })
    ).status,
    403,
  )
  await bobUnchanged(bob)
})

test('another account cannot modify data with task IDs, versions or operation IDs', async (t) => {
  const { alice, bob, db } = await startAccounts(t)
  await seedBob(bob)

  // Bob's current version is not a valid base for Alice, and the conflict does
  // not disclose Bob's task.
  await expectJSON(
    await alice.call('/api/sync/push', {
      operation: { ...fixture.complete, operation_id: 'alice-edit' },
    }),
    409,
    { current: null },
  )
  await expectJSON(
    await alice.call('/api/sync/push-batch', {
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

  // Replaying Bob's operation IDs creates Alice's own changes instead of
  // returning Bob's receipts, even with identical content.
  const replay = await alice.call('/api/sync/push', {
    operation: fixture.create,
  })
  assert.equal(replay.status, 200)
  const { change } = await replay.json()
  assert.equal(change.sequence, 5)
  const replayBatch = await alice.call('/api/sync/push-batch', {
    operation: {
      operations: [taskOperation('bob-1', 0), taskOperation('bob-2', 0)],
    },
  })
  assert.equal(replayBatch.status, 200)
  assert.deepEqual(
    (await replayBatch.json()).changes.map(({ sequence }) => sequence),
    [6, 7],
  )

  // Collection versions and operation IDs are scoped the same way.
  await expectJSON(
    await alice.call('/api/sync/collections', {
      operation: { ...bobCollections, operation_id: 'alice', base_version: 1 },
    }),
    409,
    { current: { version: 0, projects: [], boards: [] } },
  )
  await expectJSON(
    await alice.call('/api/sync/collections', {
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
  'WebSocket subscriptions only receive their own account events',
  { timeout: 5000 },
  async (t) => {
    const { alice, bob } = await startAccounts(t)
    const subscribe = async (client) => {
      const response = await client.call('/api/sync/events?protocol=1', {
        headers: { Upgrade: 'websocket' },
      })
      assert.equal(response.status, 101)
      const socket = response.webSocket
      socket.accept()
      t.after(() => socket.close())
      const messages = []
      socket.addEventListener('message', ({ data }) =>
        messages.push(JSON.parse(data)),
      )
      return messages
    }
    const aliceEvents = await subscribe(alice)
    const bobEvents = await subscribe(bob)
    const settle = () => new Promise((resolve) => setTimeout(resolve, 300))

    assert.equal(
      (await bob.call('/api/sync/push', { operation: fixture.create })).status,
      200,
    )
    await settle()
    assert.deepEqual(bobEvents, [{ type: 'tasks', sequence: 1 }])
    assert.deepEqual(aliceEvents, [])

    // Alice's subscription cannot be redirected to Bob's account.
    const crossed = await alice.call('/api/sync/events?protocol=1', {
      headers: { Upgrade: 'websocket', 'X-Famo-Sync-Account': 'account-bob' },
    })
    assert.equal(crossed.status, 403)

    assert.equal(
      (
        await alice.call('/api/sync/collections', {
          operation: bobCollections,
        })
      ).status,
      200,
    )
    await settle()
    assert.deepEqual(aliceEvents, [{ type: 'collections', version: 1 }])
    assert.deepEqual(bobEvents, [{ type: 'tasks', sequence: 1 }])
  },
)
