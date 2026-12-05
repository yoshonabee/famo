import { expect, test, type Page } from '@playwright/test'
import { execFileSync, spawn, type ChildProcess } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { createServer, type IncomingMessage, type Server } from 'node:http'
import type { AddressInfo } from 'node:net'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'

// Seeds real conflicts: a temporary database syncs with an in-memory sync
// server, which then accepts edits from a simulated second device.

type RemoteTask = Record<string, unknown> & { id: string; version: number }
type Collections = {
  version: number
  projects: { id: string; name: string; color: string; position: number }[]
  boards: unknown[]
}

const account = 'e2e'
const repository = resolve(import.meta.dirname, '..', '..')

class FakeSyncServer {
  tasks = new Map<string, RemoteTask>()
  changes: { sequence: number; task: RemoteTask }[] = []
  collections: Collections = { version: 0, projects: [], boards: [] }
  blockWrites = false
  server: Server

  constructor(readonly token: string) {
    this.server = createServer((req, res) => {
      void this.handle(req).then(
        ({ status, body }) => {
          res.writeHead(status, {
            'Content-Type': 'application/json',
            'X-Famo-Sync-Account': account,
          })
          res.end(JSON.stringify(body))
        },
        (error: unknown) => {
          res.writeHead(500)
          res.end(String(error))
        },
      )
    })
  }

  async listen() {
    await new Promise<void>((done) => this.server.listen(0, '127.0.0.1', done))
    return `http://127.0.0.1:${(this.server.address() as AddressInfo).port}`
  }

  record(task: RemoteTask) {
    this.tasks.set(task.id, task)
    const sequence = this.changes.length + 1
    this.changes.push({ sequence, task })
    return { sequence, task }
  }

  // Simulates another device saving a new version of the task.
  remoteEdit(id: string, patch: Record<string, unknown>) {
    const current = this.tasks.get(id)!
    this.record({
      ...current,
      ...patch,
      version: current.version + 1,
      updated_at: new Date().toISOString(),
    })
  }

  async handle(req: IncomingMessage) {
    if (req.headers.authorization !== `Bearer ${this.token}`)
      return { status: 401, body: { error: 'unauthorized' } }
    const url = new URL(req.url!, 'http://localhost')
    const chunks: Buffer[] = []
    for await (const chunk of req) chunks.push(chunk as Buffer)
    const input = chunks.length
      ? JSON.parse(Buffer.concat(chunks).toString())
      : null
    if (req.method === 'POST' && this.blockWrites)
      return { status: 503, body: { error: 'paused' } }
    switch (`${req.method} ${url.pathname}`) {
      case 'GET /api/sync/pull': {
        const after = Number(url.searchParams.get('after'))
        const changes = this.changes.filter(({ sequence }) => sequence > after)
        return {
          status: 200,
          body: {
            changes,
            cursor: changes.at(-1)?.sequence ?? after,
            has_more: false,
          },
        }
      }
      case 'POST /api/sync/push': {
        const current = this.tasks.get(input.task_id) ?? null
        if (input.base_version !== (current?.version ?? 0))
          return { status: 409, body: { current } }
        return {
          status: 200,
          body: {
            change: this.record({
              ...input.task,
              version: input.base_version + 1,
            }),
          },
        }
      }
      case 'GET /api/sync/collections':
        return { status: 200, body: this.collections }
      case 'POST /api/sync/collections':
        if (input.base_version !== this.collections.version)
          return { status: 409, body: { current: this.collections } }
        this.collections = {
          version: input.base_version + 1,
          projects: input.projects,
          boards: input.boards,
        }
        return { status: 200, body: this.collections }
    }
    return { status: 404, body: { error: 'not found' } }
  }
}

async function freePort() {
  const server = createServer()
  await new Promise<void>((done) => server.listen(0, '127.0.0.1', done))
  const { port } = server.address() as AddressInfo
  await new Promise((done) => server.close(done))
  return port
}

let worker: FakeSyncServer
let famo: ChildProcess
let origin: string
let directory: string
let session: string

const signInCode = 'famo-e2e-conflicts'

test.describe.configure({ timeout: 180_000 })

test.beforeAll(async () => {
  test.setTimeout(240_000)
  directory = mkdtempSync(join(tmpdir(), 'famo-conflicts-'))
  const binary = join(directory, 'famo')
  execFileSync('go', ['build', '-o', binary, './cmd/famo'], {
    cwd: repository,
    stdio: 'inherit',
  })
  worker = new FakeSyncServer(randomBytes(16).toString('hex'))
  const syncURL = await worker.listen()
  const config = join(directory, 'famo-sync.json')
  writeFileSync(
    config,
    JSON.stringify({ url: syncURL, account, interval_seconds: 1 }),
  )
  const port = await freePort()
  origin = `http://127.0.0.1:${port}`
  famo = spawn(
    binary,
    [
      '-db',
      join(directory, 'famo.db'),
      '-addr',
      `127.0.0.1:${port}`,
      '-sync-config',
      config,
    ],
    {
      env: {
        ...process.env,
        FAMO_SYNC_LOCAL_TOKEN: worker.token,
        FAMO_SIGN_IN_CODE: signInCode,
      },
      stdio: 'ignore',
    },
  )
  await expect
    .poll(
      () =>
        fetch(`${origin}/api/health`).then(
          (res) => res.ok,
          () => false,
        ),
      { timeout: 30_000 },
    )
    .toBe(true)
  // Sign in once, as from the terminal link, and reuse the session.
  const signIn = await fetch(`${origin}/api/session?code=${signInCode}`, {
    redirect: 'manual',
  })
  const cookie = /famo_session=([^;]+)/.exec(
    signIn.headers.get('set-cookie') ?? '',
  )
  if (!cookie) throw new Error(`Sign-in failed with status ${signIn.status}`)
  session = cookie[1]
})

// Cookies are not scoped by port, so only tests that use the temporary server
// replace the shared browser session with its own.
async function useTemporaryServer(page: Page) {
  await page
    .context()
    .addCookies([{ name: 'famo_session', value: session, url: origin }])
}

test.afterAll(async () => {
  famo?.kill()
  await new Promise((done) => worker?.server.close(done))
  rmSync(directory, { recursive: true, force: true })
})

async function api<T>(path: string, body?: unknown): Promise<T> {
  const headers = { Cookie: `famo_session=${session}` }
  const res = await fetch(
    `${origin}/api${path}`,
    body === undefined
      ? { headers }
      : {
          method: 'POST',
          headers: { ...headers, 'Content-Type': 'application/json' },
          body: JSON.stringify(body),
        },
  )
  const data = await res.json()
  if (!res.ok) throw new Error(`${path}: ${res.status} ${data.error}`)
  return data as T
}

type Task = { id: string; title: string; version: number }

async function seedConflicts(round: number) {
  const plan = await api<Task>('/tasks', {
    title: 'Shared plan',
    description: 'Base notes',
    scheduled_date: '2026-12-08',
  })
  const errand = await api<Task>('/tasks', { title: 'Return books' })
  const project = await api<{ id: string; version: number }>('/projects', {
    name: `Work ${round}`,
  })
  await expect
    .poll(
      () =>
        worker.tasks.has(plan.id) &&
        worker.tasks.has(errand.id) &&
        worker.collections.projects.some(({ id }) => id === project.id),
    )
    .toBe(true)

  // Both devices edit while uploads are paused.
  worker.blockWrites = true
  await api(`/tasks/${plan.id}/actions`, {
    op: 'update',
    title: 'Desktop plan',
    description: 'Desktop notes',
    version: plan.version,
  })
  await api(`/tasks/${errand.id}/actions`, {
    op: 'rename',
    title: 'Return library books',
    version: errand.version,
  })
  await api(`/projects/${project.id}`, {
    name: `Desktop work ${round}`,
    version: project.version,
  })
  worker.remoteEdit(plan.id, {
    title: 'Phone plan',
    scheduled_date: '2026-12-10',
  })
  worker.remoteEdit(errand.id, { deleted_at: new Date().toISOString() })
  worker.collections = {
    ...worker.collections,
    version: worker.collections.version + 1,
    projects: worker.collections.projects.map((item) =>
      item.id === project.id ? { ...item, name: `Phone work ${round}` } : item,
    ),
  }
  worker.blockWrites = false
  await expect
    .poll(async () => (await api<{ count: number }>('/sync/conflicts')).count, {
      timeout: 30_000,
    })
    .toBe(3)
  return { plan, errand, project }
}

async function openConflicts(page: Page, name: RegExp) {
  const indicator = page.getByRole('button', { name })
  await expect(indicator).toHaveAttribute('data-sync-status', 'conflict')
  await indicator.click()
  const dialog = page.getByRole('dialog', { name: /同步衝突|Sync conflicts/ })
  await expect(dialog).toBeVisible()
  return dialog
}

test('resolves task and Project conflicts in the app and uploads the result', async ({
  page,
}) => {
  await useTemporaryServer(page)
  const { plan, errand } = await seedConflicts(1)
  await page.goto(origin)
  const indicator = page.getByRole('button', { name: '查看 3 個同步衝突' })
  await expect(indicator).toContainText('3')
  const dialog = await openConflicts(page, /查看 3 個同步衝突/)
  await expect(dialog.getByRole('heading', { level: 2 })).toBeFocused()

  if (process.env.FAMO_SCREENSHOTS) {
    await page.evaluate(() => localStorage.setItem('famo.language', 'en'))
    for (const theme of ['moss', 'midnight']) {
      await page.evaluate(
        (theme) => localStorage.setItem('famo.theme', theme),
        theme,
      )
      await page.setViewportSize({ width: 1180, height: 1600 })
      await page.reload()
      const shot = await openConflicts(page, /Review 3 sync conflicts/)
      await shot
        .getByRole('region', { name: 'Desktop plan' })
        .getByRole('button', { name: 'Choose per field' })
        .click()
      await shot.getByRole('radio', { name: 'Use theirs for Date' }).check()
      await expect(
        shot.getByRole('button', { name: 'Save merged version' }),
      ).toBeEnabled()
      await page.mouse.move(0, 0)
      await shot.evaluate((element) => (element.scrollTop = 0))
      await page.screenshot({
        path: join(
          repository,
          'docs',
          'screenshots',
          `sync-conflicts-${theme === 'moss' ? 'light' : 'dark'}.png`,
        ),
      })
    }
    await page.evaluate(() => {
      localStorage.removeItem('famo.language')
      localStorage.removeItem('famo.theme')
    })
    await page.reload()
    await openConflicts(page, /查看 3 個同步衝突/)
  }

  // Edited on both devices: highlight differences and merge field by field.
  const planCard = dialog.getByRole('region', { name: 'Desktop plan' })
  await expect(planCard).toContainText('不同的欄位：標題, 備註, 日期')
  const changedRows = planCard.locator('tbody tr[data-differs]')
  await expect(changedRows).toHaveCount(3)
  await expect(changedRows.nth(0)).toContainText('Desktop plan')
  await expect(changedRows.nth(0)).toContainText('Phone plan')
  await expect(
    planCard.locator('tbody tr:not([data-differs])', { hasText: 'Project' }),
  ).toHaveCount(1)
  await planCard.getByRole('button', { name: '逐欄選擇' }).click()
  const theirsTitle = planCard.getByRole('radio', {
    name: '標題：使用另一台裝置的版本',
  })
  await expect(
    planCard.getByRole('radio', { name: '標題：使用我的版本' }),
  ).toBeChecked()
  await theirsTitle.focus()
  await page.keyboard.press('Space')
  await expect(theirsTitle).toBeChecked()
  await planCard.getByRole('button', { name: '儲存合併結果' }).click()
  await expect(dialog.getByRole('status')).toHaveText(
    '已解決衝突，下次同步時會上傳。',
  )
  await expect(planCard).toBeHidden()
  // Focus moves to the next conflict instead of leaving the dialog.
  await expect(dialog.locator('.sync-conflict-heading:focus')).toHaveCount(1)

  // Deleted on another device while edited here.
  const errandCard = dialog.getByRole('region', {
    name: 'Return library books',
  })
  await expect(errandCard).toContainText(
    '另一台裝置刪除了這項任務，但你在這台裝置修改了它。',
  )
  await expect(
    errandCard.getByRole('button', { name: '逐欄選擇' }),
  ).toHaveCount(0)
  await expect(errandCard.locator('tbody tr').first()).toContainText('已刪除')
  await errandCard.getByRole('button', { name: '保留我的修改並還原' }).click()
  await expect(errandCard).toBeHidden()

  // Projects and Boards: a whole-set choice.
  const collections = dialog.getByRole('region', { name: 'Projects 和 Boards' })
  await expect(collections.locator('li[data-differs]')).toHaveCount(2)
  await collections
    .getByRole('button', { name: '採用另一台裝置的版本' })
    .click()
  await expect(dialog).toContainText('沒有待處理的同步衝突。')
  await expect(dialog.getByRole('heading', { level: 2 })).toBeFocused()
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(page.getByRole('button', { name: /同步衝突/ })).toHaveCount(0)

  // The next sync uploads the choices against the reviewed server versions.
  await expect
    .poll(() => worker.tasks.get(plan.id))
    .toMatchObject({
      title: 'Phone plan',
      description: 'Desktop notes',
      scheduled_date: '2026-12-08',
      version: 3,
    })
  await expect
    .poll(() => worker.tasks.get(errand.id))
    .toMatchObject({ title: 'Return library books', deleted_at: null })
  expect(worker.collections.projects.map(({ name }) => name)).toContain(
    'Phone work 1',
  )
  await expect(page.locator('.sidebar').getByText('Phone work 1')).toBeVisible()
})

test('resolves every conflict with one choice after confirming', async ({
  page,
}) => {
  await useTemporaryServer(page)
  const { plan, errand } = await seedConflicts(2)
  // The menu bar panel hands the review to the main window.
  await page.goto(`${origin}/menu-bar.html`)
  await page.getByRole('button', { name: '查看 3 個同步衝突' }).click()
  await expect(page).toHaveURL(`${origin}/`)
  const dialog = page.getByRole('dialog', { name: '同步衝突' })
  await expect(dialog).toBeVisible()

  const keepTheirs = dialog.getByRole('button', {
    name: '全部採用另一台裝置的版本',
  })
  await keepTheirs.click()
  await expect(
    dialog.getByText('要對全部 3 個衝突採用另一台裝置的版本嗎？'),
  ).toBeVisible()
  await expect(dialog.getByRole('button', { name: '取消' })).toBeFocused()
  // Escape backs out of the confirmation without closing the dialog.
  await page.keyboard.press('Escape')
  await expect(dialog).toBeVisible()
  await expect(keepTheirs).toBeFocused()
  expect((await api<{ count: number }>('/sync/conflicts')).count).toBe(3)

  await page.keyboard.press('Enter')
  await page.keyboard.press('Tab')
  await expect(dialog.getByRole('button', { name: '確認' })).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(dialog.getByRole('status')).toHaveText(
    '已解決所有衝突，下次同步時會上傳。',
  )
  await expect(dialog).toContainText('沒有待處理的同步衝突。')
  const tasks = await api<Task[]>('/tasks')
  expect(tasks.find(({ id }) => id === plan.id)?.title).toBe('Phone plan')
  expect(tasks.some(({ id }) => id === errand.id)).toBe(false)
})

const now = '2026-12-05T08:00:00Z'
function fixtureTask(id: string, title: string, projectId: string) {
  return {
    id,
    title,
    scheduled_date: '',
    project_id: projectId,
    description: '',
    completed_at: null,
    deleted_at: null,
    created_at: now,
    updated_at: now,
    version: 2,
    links: [],
  }
}

test('names server-only Projects and polls only while visible', async ({
  page,
}) => {
  await page.clock.install()
  let reads = 0
  await page.route('**/api/sync/conflicts', (route) => {
    reads++
    return route.fulfill({
      json: {
        count: 3,
        tasks: [
          {
            task_id: 'a',
            kind: 'edited',
            local: fixtureTask('a', 'Plan trip', ''),
            remote: fixtureTask('a', 'Plan trip', 'server-only'),
            local_version: 2,
            remote_version: 2,
            fields: ['project'],
            mergeable: true,
          },
          {
            task_id: 'b',
            kind: 'edited',
            local: fixtureTask('b', 'Pack bags', ''),
            remote: fixtureTask('b', 'Pack bags', 'missing'),
            local_version: 2,
            remote_version: 2,
            fields: ['project'],
            mergeable: true,
          },
        ],
        collections: {
          local: { projects: [], boards: [] },
          remote: {
            projects: [
              {
                id: 'server-only',
                name: 'Travel',
                color: '#3B82F6',
                position: 0,
              },
            ],
            boards: [],
          },
          local_token: 'token',
          remote_version: 4,
        },
      },
    })
  })
  await page.goto('/')
  const indicator = page.getByRole('button', { name: '查看 3 個同步衝突' })
  await expect(indicator).toBeVisible()

  const setVisibility = (state: 'visible' | 'hidden') =>
    page.evaluate((state) => {
      Object.defineProperty(document, 'visibilityState', {
        configurable: true,
        get: () => state,
      })
      document.dispatchEvent(new Event('visibilitychange'))
    }, state)
  let before = reads
  await page.clock.runFor(10_500)
  await expect.poll(() => reads).toBeGreaterThan(before)
  await setVisibility('hidden')
  before = reads
  await page.clock.runFor(35_000)
  expect(reads).toBe(before)
  await setVisibility('visible')
  await expect.poll(() => reads).toBeGreaterThan(before)

  await indicator.click()
  const dialog = page.getByRole('dialog', { name: '同步衝突' })
  await expect(
    dialog.getByRole('region', { name: 'Plan trip' }).locator('tbody'),
  ).toContainText('Travel')
  await expect(
    dialog.getByRole('region', { name: 'Pack bags' }).locator('tbody'),
  ).toContainText('Project 尚未同步')
})
