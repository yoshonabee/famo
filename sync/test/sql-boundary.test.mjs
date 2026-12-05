import assert from 'node:assert/strict'
import { readdir, readFile } from 'node:fs/promises'
import { join, relative } from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import { build } from 'esbuild'

// SQL lives only in src/db/, where every statement is bound to one account.
// This check fails CI when a query or the D1 binding appears anywhere else.
const root = fileURLToPath(new URL('..', import.meta.url))

async function sources(dir) {
  const entries = await readdir(join(root, dir), { withFileTypes: true })
  const files = await Promise.all(
    entries.map((entry) => {
      const path = join(dir, entry.name)
      if (entry.isDirectory()) return sources(path)
      return /\.[cm]?[jt]s$/.test(entry.name) ? [path] : []
    }),
  )
  return files.flat()
}

const outside = [
  [/\.(prepare|batch|exec|dump)\s*\(/, 'D1 call'],
  [/\bD1Database\b|\bD1PreparedStatement\b/, 'D1 type'],
  [/\benv\.DB\b|\bDB\s*:/, 'D1 binding'],
  [
    /\b(SELECT\s[\s\S]*?\sFROM|INSERT\s+INTO|DELETE\s+FROM|UPDATE\s+\w+\s+SET|CREATE\s+(TABLE|INDEX|TRIGGER)|DROP\s+(TABLE|INDEX|TRIGGER)|ALTER\s+TABLE)\b/i,
    'SQL',
  ],
]

test('SQL and the D1 binding appear only in src/db/', async () => {
  const files = [...(await sources('src')), ...(await sources('verifier'))]
  assert.ok(files.length > 5)
  const violations = []
  for (const file of files) {
    const path = relative(root, join(root, file))
    if (path.startsWith(join('src', 'db') + '/')) continue
    const text = await readFile(join(root, file), 'utf8')
    for (const [pattern, kind] of outside) {
      const match = pattern.exec(text)
      if (match) violations.push(`${path}: ${kind}: ${match[0].slice(0, 60)}`)
    }
  }
  assert.deepEqual(violations, [])
})

test('inside src/db/, only Statements touches the D1 binding', async () => {
  const files = await sources(join('src', 'db'))
  for (const file of files) {
    if (file.endsWith('statements.ts') || file.endsWith('index.ts')) continue
    const text = await readFile(join(root, file), 'utf8')
    assert.doesNotMatch(
      text,
      /\bD1Database\b|\bdb\.(prepare|batch|exec)\b/,
      file,
    )
  }
  const index = await readFile(join(root, 'src/db/index.ts'), 'utf8')
  assert.doesNotMatch(index, /\.(prepare|batch|exec)\s*\(/)
})

test('every statement must bind the account as ?1 with numbered parameters', async () => {
  const {
    outputFiles: [{ text }],
  } = await build({
    entryPoints: [join(root, 'src/db/statements.ts')],
    bundle: true,
    format: 'esm',
    write: false,
  })
  const { assertAccountScoped, Statements } = await import(
    `data:text/javascript;base64,${Buffer.from(text).toString('base64')}`
  )
  for (const sql of [
    'SELECT * FROM sync_changes WHERE account_id = ?1',
    "SELECT json_extract(document, '$.a?') FROM sync_tasks WHERE account_id = ?1 AND task_id = ?2",
    'INSERT INTO sync_accounts (account_id) VALUES (?1)',
  ])
    assert.doesNotThrow(() => assertAccountScoped(sql), sql)
  for (const sql of [
    'SELECT * FROM sync_changes',
    'SELECT * FROM sync_changes WHERE account_id = ?',
    'SELECT * FROM sync_changes WHERE account_id = ?1 AND sequence > ?',
    'SELECT * FROM sync_changes WHERE account_id = ?2',
    'SELECT * FROM sync_changes WHERE sequence = ?1',
    'SELECT * FROM sync_changes WHERE account_id = ?10',
  ])
    assert.throws(() => assertAccountScoped(sql), Error, sql)

  const bound = []
  const db = {
    prepare: (sql) => ({ bind: (...params) => bound.push([sql, params]) }),
  }
  new Statements(db, 'alice').prepare(
    'SELECT 1 FROM sync_tasks WHERE account_id = ?1 AND task_id = ?2',
    'task',
  )
  assert.deepEqual(bound[0][1], ['alice', 'task'])
  for (const account of ['', 'a b', 'x'.repeat(129), undefined])
    assert.throws(() => new Statements(db, account), /Invalid sync account ID/)
})
