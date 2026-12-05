import assert from 'node:assert/strict'
import test from 'node:test'
import {
  expectJSON,
  localOrigin,
  localToken,
  request,
  start,
} from './harness.mjs'

const accessVars = {
  ACCESS_HOST: 'famo.example.com',
  ACCESS_ISSUER: 'https://famo.cloudflareaccess.com',
  ACCESS_AUDIENCE: 'aud',
  ACCESS_EMAIL: 'owner@example.com',
  ACCESS_ACCOUNT_ID: 'owner',
}
const browser = {
  local: false,
  headers: { 'Sec-Fetch-Site': 'same-origin', Origin: localOrigin },
}

test('AUTH_MODE=local selects local mode even when Access is configured', async (t) => {
  const { worker } = await start(t, {
    bindings: {
      ...accessVars,
      AUTH_MODE: 'local',
      LOCAL_SYNC_TOKEN: localToken,
    },
  })
  const pulled = await request(worker, '/api/sync/pull')
  assert.equal(pulled.status, 200)
  assert.equal(pulled.headers.get('X-Famo-Sync-Account'), 'personal')
  assert.equal((await request(worker, '/', browser)).status, 200)
  // Local mode still requires loopback.
  assert.equal(
    (await request(worker, '/api/sync/pull', { origin: 'http://example.com' }))
      .status,
    403,
  )
})

test('without AUTH_MODE, any Access variable keeps Access mode', async (t) => {
  const { worker } = await start(t, {
    bindings: {
      ACCESS_EMAIL: 'owner@example.com',
      LOCAL_SYNC_TOKEN: localToken,
    },
  })
  await expectJSON(await request(worker, '/api/sync/pull'), 403, {
    error: 'Access denied',
  })
})

test('AUTH_MODE=access ignores the local test token', async (t) => {
  const { worker } = await start(t, {
    bindings: { AUTH_MODE: 'access', LOCAL_SYNC_TOKEN: localToken },
  })
  await expectJSON(await request(worker, '/api/sync/pull'), 403, {
    error: 'Access denied',
  })
  assert.equal((await request(worker, '/', browser)).status, 403)
})

test('AUTH_MODE=local without a token and unknown modes reject every request', async (t) => {
  for (const bindings of [
    { AUTH_MODE: 'local' },
    { AUTH_MODE: 'none', LOCAL_SYNC_TOKEN: localToken },
    { AUTH_MODE: 'open', LOCAL_SYNC_TOKEN: localToken },
  ]) {
    const { worker } = await start(t, { bindings })
    await expectJSON(await request(worker, '/api/sync/pull'), 403, {
      error: 'Access denied',
    })
    assert.notEqual((await request(worker, '/', browser)).status, 200)
  }
})
