import assert from 'node:assert/strict'
import test from 'node:test'
import {
  countRows,
  eventually,
  expectJSON,
  fixture,
  localToken,
  migrate,
  request,
  start,
  taskOperation,
} from './harness.mjs'

const local = { LOCAL_SYNC_TOKEN: localToken }
const push = (worker, operation) =>
  request(worker, '/api/sync/push', { operation })
const batch = (worker, operations) =>
  request(worker, '/api/sync/push-batch', { operation: { operations } })
const putCollections = (worker, operation) =>
  request(worker, '/api/sync/collections', { operation })

// Builds a value of the given length for a shared limit case. Multi-byte
// characters check that lengths count code points rather than bytes.
function limitValue({ field, length }) {
  switch (field) {
    case 'links':
      return Array.from({ length }, (_, i) => ({
        url: `https://example.com/${i}`,
      }))
    case 'link_url': {
      const prefix = 'https://example.com/'
      return [{ url: prefix + 'a'.repeat(length - prefix.length) }]
    }
    default:
      return '界'.repeat(length)
  }
}

const taskField = { title: 'title', description: 'description' }

test('the shared limit cases match the protocol limits', () => {
  const { limits, limit_cases: cases } = fixture
  const byField = {
    title: limits.title_max_length,
    description: limits.description_max_length,
    links: limits.links_max_count,
    link_url: limits.link_url_max_length,
    project_name: limits.project_name_max_length,
    board_name: limits.board_name_max_length,
  }
  for (const { field, length, accepted } of cases) {
    assert.equal(length <= byField[field], accepted, field)
  }
  assert.deepEqual(
    new Set(cases.map(({ field }) => field)),
    new Set(Object.keys(byField)),
  )
})

test('pushes and collections enforce the shared field limits', async (t) => {
  const { worker } = await start(t, { bindings: local })
  let version = 0
  for (const [index, limitCase] of fixture.limit_cases.entries()) {
    const { field, target, accepted } = limitCase
    const value = limitValue(limitCase)
    const rejected = {
      error: 'Field exceeds sync limit',
      code: 'limit_exceeded',
      field,
      limit: fixture.limit_cases.find(
        (other) => other.field === field && other.accepted,
      ).length,
    }
    if (target === 'task') {
      const patch =
        field in taskField ? { [taskField[field]]: value } : { links: value }
      const single = taskOperation(`single-${index}`, 0, patch)
      const grouped = [
        taskOperation(`batch-a-${index}`, 0),
        taskOperation(`batch-b-${index}`, 0, patch),
      ]
      for (const response of [
        await push(worker, single),
        await batch(worker, grouped),
      ]) {
        if (accepted) assert.equal(response.status, 200, field)
        else await expectJSON(response, 422, rejected)
      }
      continue
    }
    const project = { id: 'home', name: 'Home', color: '#4F9D69', position: 0 }
    const operation = {
      operation_id: `collections-${index}`,
      base_version: version,
      projects: [
        field === 'project_name' ? { ...project, name: value } : project,
      ],
      boards:
        field === 'board_name'
          ? [{ id: 'b', name: value, icon: 'house', project_ids: ['home'] }]
          : [],
    }
    const response = await putCollections(worker, operation)
    if (accepted) {
      assert.equal(response.status, 200, field)
      version++
    } else await expectJSON(response, 422, rejected)
  }
})

test('task quotas count live tasks and always accept deletions', async (t) => {
  const { worker, db } = await start(t, {
    bindings: { ...local, SYNC_MAX_TASKS: '2' },
  })
  const quota = {
    error: 'Sync quota exceeded',
    code: 'quota_exceeded',
    quota: 'tasks',
    limit: 2,
  }
  assert.equal((await push(worker, taskOperation('one', 0))).status, 200)
  assert.equal((await push(worker, taskOperation('two', 0))).status, 200)
  await expectJSON(await push(worker, taskOperation('three', 0)), 422, quota)
  await expectJSON(
    await batch(worker, [
      taskOperation('three', 0),
      taskOperation('one', 1, { title: 'Edited' }),
    ]),
    422,
    quota,
  )
  // Editing a live task does not need room.
  assert.equal(
    (await push(worker, taskOperation('one', 1, { title: 'Edited' }))).status,
    200,
  )
  // A batch that deletes one task and creates another stays within the quota.
  const deleted = taskOperation('two', 1, {
    deleted_at: '2026-11-02T00:00:00Z',
  })
  const swap = await batch(worker, [deleted, taskOperation('three', 0)])
  assert.equal(swap.status, 200)
  // A rejected write records nothing and the counters follow the history.
  assert.equal(await countRows(db, 'SELECT 1 FROM sync_changes'), 5)
  const usage = await db
    .prepare('SELECT live_tasks FROM sync_accounts WHERE account_id = ?')
    .bind('personal')
    .first('live_tasks')
  assert.equal(usage, 2)
  // Restoring a deleted task needs room again.
  await expectJSON(
    await push(worker, taskOperation('two', 2, { deleted_at: null })),
    422,
    quota,
  )
})

test('stored byte quotas reject growth but keep deletions available', async (t) => {
  const document = JSON.stringify(taskOperation('one', 0).task)
  const limit = Math.floor(document.length * 2.5)
  const { worker } = await start(t, {
    bindings: { ...local, SYNC_MAX_STORED_BYTES: String(limit) },
  })
  assert.equal((await push(worker, taskOperation('one', 0))).status, 200)
  assert.equal((await push(worker, taskOperation('two', 0))).status, 200)
  await expectJSON(await push(worker, taskOperation('three', 0)), 422, {
    error: 'Sync quota exceeded',
    code: 'quota_exceeded',
    quota: 'stored_bytes',
    limit,
  })
  const removed = taskOperation('one', 1, {
    deleted_at: '2026-11-02T00:00:00Z',
  })
  assert.equal((await push(worker, removed)).status, 200)
})

test('Project and Board quotas apply to collection snapshots', async (t) => {
  const { worker } = await start(t, {
    bindings: { ...local, SYNC_MAX_PROJECTS: '1', SYNC_MAX_BOARDS: '1' },
  })
  const project = (id) => ({ id, name: id, color: '#4F9D69', position: null })
  const board = (id) => ({ id, name: id, icon: 'house', project_ids: [] })
  const operation = (projects, boards) => ({
    operation_id: `op-${projects.length}-${boards.length}`,
    base_version: 0,
    projects,
    boards,
  })
  await expectJSON(
    await putCollections(
      worker,
      operation([project('a'), project('b')], [board('x')]),
    ),
    422,
    {
      error: 'Sync quota exceeded',
      code: 'quota_exceeded',
      quota: 'projects',
      limit: 1,
    },
  )
  await expectJSON(
    await putCollections(
      worker,
      operation([project('a')], [board('x'), board('y')]),
    ),
    422,
    {
      error: 'Sync quota exceeded',
      code: 'quota_exceeded',
      quota: 'boards',
      limit: 1,
    },
  )
  assert.equal(
    (await putCollections(worker, operation([project('a')], [board('x')])))
      .status,
    200,
  )
})

test('rate limits return 429 with Retry-After per account and per address', async (t) => {
  const limiter = (limit) => ({
    namespace_id: String(1000 + limit),
    simple: { limit, period: 60 },
  })
  const account = await start(t, {
    bindings: { ...local, SYNC_RATE_LIMIT_RETRY_AFTER: '30' },
    ratelimits: { SYNC_ACCOUNT_RATE_LIMITER: limiter(2) },
  })
  for (const path of ['/api/sync/pull', '/api/sync/collections'])
    assert.equal((await request(account.worker, path)).status, 200)
  const limited = await request(account.worker, '/api/sync/pull')
  assert.equal(limited.headers.get('Retry-After'), '30')
  await expectJSON(limited, 429, {
    error: 'Too many sync requests',
    code: 'rate_limited',
  })
  // Writes count toward the same account budget and record nothing.
  assert.equal((await push(account.worker, fixture.create)).status, 429)
  assert.equal(await countRows(account.db, 'SELECT 1 FROM sync_changes'), 0)

  const address = await start(t, {
    bindings: local,
    ratelimits: { SYNC_IP_RATE_LIMITER: limiter(1) },
  })
  const from = (ip, headers = {}) =>
    request(address.worker, '/api/sync/pull', {
      headers: { 'CF-Connecting-IP': ip, ...headers },
    })
  assert.equal((await from('192.0.2.1')).status, 200)
  const blocked = await from('192.0.2.1', { Authorization: 'Bearer wrong' })
  // The address limit applies before authentication.
  assert.equal(blocked.status, 429)
  assert.equal(blocked.headers.get('Retry-After'), '60')
  assert.equal((await from('192.0.2.2')).status, 200)
})

// Moves an account's history into the past so compaction can act on it.
async function age(db, seconds) {
  await db
    .prepare('UPDATE sync_changes SET created_at = created_at - ?')
    .bind(seconds)
    .run()
}

const day = 24 * 60 * 60

test('compaction drops superseded changes and keeps current versions', async (t) => {
  const { worker, db } = await start(t, {
    bindings: { ...local, SYNC_COMPACTION_INTERVAL_SECONDS: '0' },
  })
  for (const operation of [fixture.create, fixture.complete])
    assert.equal((await push(worker, operation)).status, 200)
  await age(db, 31 * day)
  const before = await db
    .prepare('SELECT stored_bytes FROM sync_accounts')
    .first('stored_bytes')
  // Any accepted write starts compaction in the background.
  assert.equal((await push(worker, taskOperation('other', 0))).status, 200)
  await eventually(async () =>
    assert.equal(await countRows(db, 'SELECT 1 FROM sync_changes'), 2),
  )
  const after = await db
    .prepare('SELECT stored_bytes FROM sync_accounts')
    .first('stored_bytes')
  assert.ok(after < before + 1000 && after > 0)
  // A client behind the removed change still converges on the current version.
  await expectJSON(await request(worker, '/api/sync/pull?after=0'), 200, {
    changes: [
      fixture.changes[1],
      { sequence: 3, task: taskOperation('other', 0).task },
    ],
    cursor: 3,
    has_more: false,
  })
  await expectJSON(await request(worker, '/api/sync/pull?after=1'), 200, {
    changes: [
      fixture.changes[1],
      { sequence: 3, task: taskOperation('other', 0).task },
    ],
    cursor: 3,
    has_more: false,
  })
})

test('compaction keeps recent tombstones and requires a resync behind the horizon', async (t) => {
  const { worker, db } = await start(t, {
    bindings: { ...local, SYNC_COMPACTION_INTERVAL_SECONDS: '0' },
  })
  for (const operation of [fixture.create, fixture.complete, fixture.delete])
    assert.equal((await push(worker, operation)).status, 200)
  await age(db, 60 * day)
  assert.equal((await push(worker, taskOperation('kept', 0))).status, 200)
  // Superseded rows go after 30 days; the tombstone stays for offline devices.
  await eventually(async () =>
    assert.equal(await countRows(db, 'SELECT 1 FROM sync_changes'), 2),
  )
  await expectJSON(await request(worker, '/api/sync/pull?after=1'), 200, {
    changes: [
      fixture.changes[2],
      { sequence: 4, task: taskOperation('kept', 0).task },
    ],
    cursor: 4,
    has_more: false,
  })

  await age(db, 150 * day)
  assert.equal((await push(worker, taskOperation('newer', 0))).status, 200)
  await eventually(async () =>
    assert.equal(
      await countRows(db, 'SELECT 1 FROM sync_tasks WHERE deleted = 1'),
      0,
    ),
  )
  await expectJSON(await request(worker, '/api/sync/pull?after=2'), 410, {
    error: 'Cursor is older than the compaction horizon',
    code: 'resync_required',
    horizon: 3,
  })
  // A full download and a cursor at or past the horizon keep working.
  const full = await request(worker, '/api/sync/pull?after=0')
  assert.equal(full.status, 200)
  assert.deepEqual(
    (await full.json()).changes.map(({ task }) => task.id),
    ['kept', 'newer'],
  )
  assert.equal((await request(worker, '/api/sync/pull?after=3')).status, 200)
  const usage = await db
    .prepare('SELECT live_tasks, compacted_through FROM sync_accounts')
    .first()
  assert.deepEqual(usage, { live_tasks: 2, compacted_through: 3 })
})

test('compaction runs at most once per interval', async (t) => {
  const { worker, db } = await start(t, { bindings: local })
  for (const operation of [fixture.create, fixture.complete])
    assert.equal((await push(worker, operation)).status, 200)
  await age(db, 31 * day)
  assert.equal((await push(worker, taskOperation('other', 0))).status, 200)
  // The first write claimed today's pass before the history was old enough.
  await new Promise((resolve) => setTimeout(resolve, 200))
  assert.equal(await countRows(db, 'SELECT 1 FROM sync_changes'), 3)
})

test('the limits migration backfills counters from existing history', async (t) => {
  const { worker, db } = await start(t, { bindings: local }, 2)
  const insert = db.prepare(`
    INSERT INTO sync_changes (account_id, operation_id, task_id, version, document)
    VALUES (?, ?, ?, ?, ?)
  `)
  const doc = (id, version, deleted_at = null) =>
    JSON.stringify({ ...fixture.create.task, id, version, deleted_at })
  await db.batch([
    insert.bind('personal', 'op-1', 'a', 1, doc('a', 1)),
    insert.bind('personal', 'op-2', 'b', 1, doc('b', 1)),
    insert.bind(
      'personal',
      'op-3',
      'b',
      2,
      doc('b', 2, '2026-11-02T00:00:00Z'),
    ),
    insert.bind('other', 'op-4', 'c', 1, doc('c', 1)),
  ])
  await migrate(db, 3, 2)
  const accounts = await db
    .prepare(
      `SELECT account_id, live_tasks, stored_bytes > 0 AS stored,
         compacted_through FROM sync_accounts ORDER BY account_id`,
    )
    .all()
  assert.deepEqual(accounts.results, [
    { account_id: 'other', live_tasks: 1, stored: 1, compacted_through: 0 },
    { account_id: 'personal', live_tasks: 1, stored: 1, compacted_through: 0 },
  ])
  assert.equal(
    await countRows(db, 'SELECT 1 FROM sync_changes WHERE created_at = 0'),
    0,
  )
  assert.deepEqual(
    (
      await db
        .prepare('SELECT task_id, deleted FROM sync_tasks ORDER BY task_id')
        .all()
    ).results,
    [
      { task_id: 'a', deleted: 0 },
      { task_id: 'b', deleted: 1 },
      { task_id: 'c', deleted: 0 },
    ],
  )
  // Later writes keep the backfilled counters current.
  const restore = taskOperation('b', 2)
  assert.equal((await push(worker, restore)).status, 200)
  assert.equal(
    await db
      .prepare('SELECT live_tasks FROM sync_accounts WHERE account_id = ?')
      .bind('personal')
      .first('live_tasks'),
    2,
  )
})
