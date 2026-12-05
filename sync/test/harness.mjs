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
  ['0001_sync.sql', '0002_collections.sql', '0003_limits.sql'].map((file) =>
    readFile(new URL(`../migrations/${file}`, import.meta.url), 'utf8'),
  ),
)
export const {
  outputFiles: [{ text: script }],
} = await build({
  entryPoints: [new URL('../src/index.ts', import.meta.url).pathname],
  bundle: true,
  format: 'esm',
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
