import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { build } from 'esbuild'
import { exportJWK, generateKeyPair, SignJWT } from 'jose'
import { convertV4MiniflareOptions, Miniflare, Response } from 'miniflare'

export { Response }

export const fixture = JSON.parse(
  await readFile(new URL('../protocol-v1.json', import.meta.url), 'utf8'),
)
export const migrations = await Promise.all(
  [
    '0001_sync.sql',
    '0002_collections.sql',
    '0003_limits.sql',
    '0004_task_sequence_index.sql',
  ].map((file) =>
    readFile(new URL(`../migrations/${file}`, import.meta.url), 'utf8'),
  ),
)
export const {
  outputFiles: [{ text: script }],
} = await build({
  entryPoints: [new URL('../src/index.ts', import.meta.url).pathname],
  bundle: true,
  format: 'esm',
  external: ['cloudflare:workers'],
  write: false,
})

export const localOrigin = 'http://localhost'
export const localToken = 'test-local-token'

export async function start(t, options = {}, applied = migrations.length) {
  const worker = new Miniflare(
    convertV4MiniflareOptions({
      script,
      modules: true,
      compatibilityDate: '2026-11-01',
      durableObjects: {
        SYNC_EVENTS: { className: 'SyncEvents', useSQLite: true },
      },
      d1Databases: { DB: 'famo-test' },
      serviceBindings: {
        ASSETS: (request) => {
          switch (new URL(request.url).pathname) {
            case '/':
              return new Response('<title>Famo</title>', {
                headers: { 'Content-Type': 'text/html' },
              })
            case '/famo-web-build.txt':
              return new Response('a'.repeat(64))
            case '/assets/app.js':
              return new Response('export {}', {
                headers: { 'Content-Type': 'text/javascript' },
              })
            default:
              return new Response(null, { status: 404 })
          }
        },
      },
      ...options,
    }),
  )
  t.after(() => worker.dispose())
  const db = await worker.getD1Database('DB')
  await migrate(db, applied)
  return { worker, db }
}

export async function migrate(db, count = migrations.length, from = 0) {
  await db.batch(
    migrations.slice(from, count).flatMap((migration) =>
      migration
        .trim()
        .split(/\n\n+/)
        .map((statement) => db.prepare(statement)),
    ),
  )
}

// Signs Cloudflare Access assertions for tests that run in Access mode.
export async function accessIssuer(
  issuer = 'https://famo.cloudflareaccess.com',
) {
  const { publicKey, privateKey } = await generateKeyPair('RS256', {
    extractable: true,
  })
  const jwk = {
    ...(await exportJWK(publicKey)),
    kid: 'access-key',
    alg: 'RS256',
  }
  return {
    issuer,
    certs(request) {
      assert.equal(request.url, `${issuer}/cdn-cgi/access/certs`)
      return Response.json({ keys: [jwk] })
    },
    token(claims, audience) {
      return new SignJWT({ type: 'app', ...claims })
        .setProtectedHeader({ alg: 'RS256', kid: jwk.kid })
        .setIssuedAt()
        .setIssuer(issuer)
        .setAudience([audience])
        .setExpirationTime('5m')
        .sign(privateKey)
    },
  }
}

export function countRows(db, sql, ...params) {
  return db
    .prepare(`SELECT count(*) AS n FROM (${sql})`)
    .bind(...params)
    .first('n')
}

// Background work (notifications, compaction) runs after the response.
export async function eventually(check, timeout = 3000) {
  const deadline = Date.now() + timeout
  for (;;) {
    try {
      return await check()
    } catch (error) {
      if (Date.now() > deadline) throw error
      await new Promise((resolve) => setTimeout(resolve, 25))
    }
  }
}

export function request(
  worker,
  path,
  { origin = localOrigin, operation, headers, local = true } = {},
) {
  return worker.dispatchFetch(new URL(path, origin), {
    method: operation ? 'POST' : 'GET',
    body: operation ? JSON.stringify(operation) : undefined,
    headers: {
      ...(local ? { Authorization: `Bearer ${localToken}` } : {}),
      ...(operation ? { 'Content-Type': 'application/json' } : {}),
      ...headers,
    },
  })
}

export async function expectJSON(response, status, body) {
  assert.equal(response.status, status)
  assert.deepEqual(await response.json(), body)
}

export function taskOperation(id, baseVersion, patch = {}) {
  return {
    operation_id: `op-${id}-${baseVersion}`,
    task_id: id,
    base_version: baseVersion,
    task: { ...fixture.create.task, id, version: baseVersion + 1, ...patch },
  }
}

export const {
  outputFiles: [{ text: verifierScript }],
} = await build({
  entryPoints: [new URL('../verifier/index.ts', import.meta.url).pathname],
  bundle: true,
  format: 'esm',
  external: ['cloudflare:workers'],
  write: false,
})

// A token verifier for tests. TOKENS maps each token to the verify result:
// null, "throw", or overrides of a default identity. Times are offsets from
// the moment of the call, or an ISO 8601 `sync.until`.
const fakeVerifier = `
import { WorkerEntrypoint } from 'cloudflare:workers'
export class FakeVerifier extends WorkerEntrypoint {
  async verify(token, audience) {
    const tokens = JSON.parse(this.env.TOKENS)
    if (audience !== 'sync' || !(token in tokens)) return null
    const entry = tokens[token]
    if (entry === null) return null
    if (entry === 'throw') throw new Error('verifier outage')
    const now = Date.now()
    const { expires_offset_ms = 3_600_000, sync = {}, ...identity } = entry
    const { until_offset_ms, ...capability } = sync
    return {
      accountID: 'account-' + token,
      expiresAt: now + expires_offset_ms,
      ...identity,
      sync: {
        allowed: true,
        until: until_offset_ms === undefined ? null : now + until_offset_ms,
        ...capability,
        // Shared cases give until as ISO 8601; the RPC carries milliseconds.
        ...(typeof capability.until === 'string'
          ? { until: Date.parse(capability.until) }
          : {}),
      },
    }
  }
}
export default { fetch: () => new Response('Not found', { status: 404 }) }
`

// Calls SyncAdmin over RPC, as another Worker with a Service Binding would.
const adminClient = `
export default {
  async fetch(request, env) {
    const { method, args } = await request.json()
    try {
      const result = await env.ADMIN[method](...args)
      if (result instanceof ReadableStream) return new Response(result)
      return Response.json(result)
    } catch (error) {
      return Response.json({ error: String(error.message) }, { status: 500 })
    }
  },
}
`

export const bearerOrigin = 'https://sync.example.com'

/**
 * Starts the sync Worker in bearer mode with a fake or the reference token
 * verifier, plus a Worker that calls SyncAdmin through a Service Binding.
 */
export async function startBearer(
  t,
  { tokens = {}, bindings = {}, verifier = 'fake', verifierBindings } = {},
) {
  const reference = verifier === 'reference'
  const mf = new Miniflare(
    convertV4MiniflareOptions({
      workers: [
        {
          name: 'sync',
          script,
          modules: true,
          compatibilityDate: '2026-11-01',
          bindings: { AUTH_MODE: 'bearer', ...bindings },
          d1Databases: { DB: 'bearer-sync' },
          durableObjects: {
            SYNC_EVENTS: { className: 'SyncEvents', useSQLite: true },
          },
          serviceBindings:
            verifier === null
              ? {}
              : {
                  TOKEN_VERIFIER: {
                    name: 'verifier',
                    entrypoint: reference
                      ? 'StaticTokenVerifier'
                      : 'FakeVerifier',
                  },
                },
        },
        {
          name: 'verifier',
          script: reference ? verifierScript : fakeVerifier,
          modules: true,
          compatibilityDate: '2026-11-01',
          bindings: verifierBindings ?? { TOKENS: JSON.stringify(tokens) },
        },
        {
          name: 'admin',
          script: adminClient,
          modules: true,
          compatibilityDate: '2026-11-01',
          serviceBindings: {
            ADMIN: { name: 'sync', entrypoint: 'SyncAdmin' },
          },
        },
      ],
    }),
  )
  t.after(() => mf.dispose())
  const db = await mf.getD1Database('DB', 'sync')
  await migrate(db)
  const adminWorker = await mf.getWorker('admin')
  const admin = async (method, ...args) => {
    const response = await adminWorker.fetch('http://admin/', {
      method: 'POST',
      body: JSON.stringify({ method, args }),
    })
    if (response.status !== 200) throw new Error((await response.json()).error)
    return method === 'export' ? response.text() : response.json()
  }
  const client =
    (token) =>
    (path, { operation, headers } = {}) =>
      mf.dispatchFetch(new URL(path, bearerOrigin), {
        method: operation ? 'POST' : 'GET',
        body: operation ? JSON.stringify(operation) : undefined,
        headers: {
          ...(token === undefined ? {} : { Authorization: `Bearer ${token}` }),
          ...(operation ? { 'Content-Type': 'application/json' } : {}),
          ...headers,
        },
      })
  return { mf, db, admin, client }
}

// Opens an event subscription and records its messages and close event.
export async function subscribe(t, call) {
  const response = await call('/api/sync/events', {
    headers: { Upgrade: 'websocket' },
  })
  assert.equal(response.status, 101)
  const socket = response.webSocket
  socket.accept()
  t.after(() => {
    try {
      socket.close()
    } catch {}
  })
  const messages = []
  socket.addEventListener('message', ({ data }) =>
    messages.push(JSON.parse(data)),
  )
  const closed = new Promise((resolve) =>
    socket.addEventListener('close', ({ code, reason }) =>
      resolve({ code, reason }),
    ),
  )
  return { socket, messages, closed }
}
