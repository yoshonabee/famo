import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import test from 'node:test'
import {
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
  boards: [],
}

function expectError(response, name, overrides = {}) {
  const expected = fixture.errors[name]
  assert.equal(response.status, expected.status)
  for (const [header, value] of Object.entries(expected.headers ?? {}))
    assert.equal(response.headers.get(header), value)
  return response
    .json()
    .then((body) => assert.deepEqual(body, { ...expected.body, ...overrides }))
}

test('the shared auth cases map verifier results to responses', async (t) => {
  const tokens = Object.fromEntries(
    fixture.auth_cases.map(({ verify }, index) => [`case-${index}`, verify]),
  )
  const { client, db } = await startBearer(t, { tokens })
  for (const [index, authCase] of fixture.auth_cases.entries()) {
    const call = client(`case-${index}`)
    const started = Date.now()
    const requests = [
      () => call('/api/sync/pull?after=0'),
      () => call('/api/sync/collections'),
      () =>
        call('/api/sync/push', { operation: taskOperation(`t${index}`, 0) }),
      () =>
        call('/api/sync/push-batch', {
          operation: { operations: [taskOperation(`b${index}`, 0)] },
        }),
      () =>
        call('/api/sync/collections', {
          operation: { ...collections, operation_id: `c${index}` },
        }),
      () => call('/api/sync/events', { headers: { Upgrade: 'websocket' } }),
    ]
    for (const send of requests) {
      const response = await send()
      if (authCase.status === 200) {
        assert.ok(
          [101, 200, 409].includes(response.status),
          `${authCase.name}: ${response.status}`,
        )
        response.webSocket?.accept()
        response.webSocket?.close()
        assert.equal(
          response.headers.get('X-Famo-Sync-Account'),
          `account-case-${index}`,
        )
        continue
      }
      assert.equal(response.status, authCase.status, authCase.name)
      const body = await response.clone().json()
      assert.equal(body.code, authCase.code, authCase.name)
      if (authCase.code === 'sync_not_allowed') {
        // The account is known, so the response names it.
        assert.equal(
          response.headers.get('X-Famo-Sync-Account'),
          `account-case-${index}`,
        )
        const offset = authCase.verify.sync.until_offset_ms
        if (offset === undefined) assert.equal(body.until, null)
        else
          assert.ok(
            body.until >= started + offset && body.until <= Date.now() + offset,
          )
        await expectError(response, 'sync_not_allowed', { until: body.until })
      } else {
        assert.equal(response.headers.get('X-Famo-Sync-Account'), null)
        await expectError(response, authCase.code)
      }
    }
  }
  // Only the allowed cases wrote anything.
  const accounts = await db
    .prepare('SELECT DISTINCT account_id FROM sync_changes ORDER BY account_id')
    .all()
  assert.deepEqual(
    accounts.results.map(({ account_id }) => account_id),
    fixture.auth_cases
      .flatMap(({ status }, index) =>
        status === 200 ? [`account-case-${index}`] : [],
      )
      .sort(),
  )
})

test('bearer mode accepts only the Authorization header and serves no web app', async (t) => {
  const { client } = await startBearer(t, { tokens: { alice: {} } })
  const anonymous = client(undefined)
  await expectJSON(await anonymous('/api/sync/pull'), 401, {
    error: 'Missing bearer token',
    code: 'invalid_token',
  })
  const unauthenticated = [
    { Authorization: 'Basic YWxpY2U6' },
    { Authorization: 'Bearer' },
    { Authorization: 'Bearer alice extra' },
    { Authorization: `Bearer ${'a'.repeat(4097)}` },
    { Authorization: 'Bearer unknown' },
  ]
  for (const headers of unauthenticated) {
    await expectError(
      await anonymous('/api/sync/pull', { headers }),
      'invalid_token',
    )
  }
  // Cookies, query strings and Access headers never carry the token.
  for (const [path, headers] of [
    ['/api/sync/pull?access_token=alice', {}],
    ['/api/sync/pull', { Cookie: 'token=alice' }],
    ['/api/sync/pull', { 'Cf-Access-Jwt-Assertion': 'alice' }],
  ]) {
    const response = await anonymous(path, { headers })
    assert.equal(response.status, 401)
  }

  const alice = client('alice')
  const pulled = await alice('/api/sync/pull')
  assert.equal(pulled.status, 200)
  assert.equal(pulled.headers.get('Cache-Control'), 'no-store')
  // A service client needs no Origin header for writes.
  await expectJSON(
    await alice('/api/sync/push', { operation: fixture.create }),
    200,
    { change: fixture.changes[0] },
  )
  for (const path of ['/', '/index.html', '/assets/app.js']) {
    assert.equal((await alice(path)).status, 404)
    assert.equal((await anonymous(path)).status, 404)
  }
  assert.equal((await alice('/api/sync/unknown')).status, 404)
  assert.equal(
    (
      await alice('/api/sync/pull', {
        headers: { 'X-Famo-Sync-Account': 'account-bob' },
      })
    ).status,
    403,
  )
})

test('bearer mode fails closed without a verifier binding', async (t) => {
  const { client } = await startBearer(t, { verifier: null })
  await expectError(await client('token')('/api/sync/pull'), 'auth_unavailable')
  assert.equal((await client(undefined)('/api/sync/pull')).status, 401)
})

test(
  'subscriptions close when the session expires or sync stops being allowed',
  { timeout: 10_000 },
  async (t) => {
    const { client, admin } = await startBearer(t, {
      tokens: {
        expiring: { accountID: 'account-a', expires_offset_ms: 1000 },
        ending: {
          accountID: 'account-a',
          sync: { allowed: true, until_offset_ms: 1000 },
        },
        lasting: { accountID: 'account-a' },
      },
    })
    await subscribe(t, client('expiring'))
    await subscribe(t, client('ending'))
    await subscribe(t, client('lasting'))
    // No event is published, so only the Durable Object alarm can close the
    // two short sessions. Miniflare delivers a server close frame to the test
    // client only on disposal, so count the subscriptions that remain open
    // on the server instead: disconnect closes every open one.
    await new Promise((resolve) => setTimeout(resolve, 2000))
    assert.deepEqual(await admin('disconnect', 'account-a'), { closed: 1 })
  },
)

test('the reference verifier accepts tokens listed by SHA-256 in its secret', async (t) => {
  const sha256 = (token) => createHash('sha256').update(token).digest('hex')
  const entries = [
    {
      token_sha256: sha256('mac-token'),
      account_id: 'personal',
      session_id: 'mac',
    },
    {
      token_sha256: sha256('paused-token').toUpperCase(),
      account_id: 'personal',
      sync_allowed: false,
    },
    {
      token_sha256: sha256('ended-token'),
      account_id: 'personal',
      sync_until: '2020-01-01T00:00:00Z',
    },
  ]
  const { client } = await startBearer(t, {
    verifier: 'reference',
    verifierBindings: { SYNC_TOKENS: JSON.stringify(entries) },
  })
  const mac = await client('mac-token')('/api/sync/push', {
    operation: fixture.create,
  })
  assert.equal(mac.headers.get('X-Famo-Sync-Account'), 'personal')
  await expectJSON(mac, 200, { change: fixture.changes[0] })
  await expectError(
    await client('paused-token')('/api/sync/pull'),
    'sync_not_allowed',
    { until: null },
  )
  await expectError(
    await client('ended-token')('/api/sync/pull'),
    'sync_not_allowed',
    {
      until: Date.parse('2020-01-01T00:00:00Z'),
    },
  )
  await expectError(
    await client('other-token')('/api/sync/pull'),
    'invalid_token',
  )
  // The secret holds hashes, so the hash itself is not a token.
  await expectError(
    await client(sha256('mac-token'))('/api/sync/pull'),
    'invalid_token',
  )
})

test('the reference verifier fails closed on a malformed secret', async (t) => {
  for (const secret of [
    'not json',
    '{}',
    '[{"token_sha256":"00","account_id":"a"}]',
  ]) {
    const { client } = await startBearer(t, {
      verifier: 'reference',
      verifierBindings: { SYNC_TOKENS: secret },
    })
    await expectError(
      await client('token')('/api/sync/pull'),
      'auth_unavailable',
    )
  }
})
