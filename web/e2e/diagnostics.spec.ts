import { expect, test, type Page } from '@playwright/test'

type Status = {
  crash_reporting: boolean
  usage_statistics: boolean
  crash_available: boolean
  stats_available: boolean
  notice_pending: boolean
  install_id?: string
  log_dir: string
}

async function openGeneralSettings(page: Page, name = '設定') {
  await page.getByRole('button', { name, exact: true }).click()
}

// Serves a stateful fake of the diagnostics API for a build with remote sinks.
async function mockDiagnostics(page: Page, initial: Partial<Status> = {}) {
  const state: Status = {
    crash_reporting: false,
    usage_statistics: false,
    crash_available: true,
    stats_available: true,
    notice_pending: true,
    log_dir: '~/Library/Application Support/Famo/famo-diagnostics',
    ...initial,
  }
  const posts: { path: string; body: unknown }[] = []
  let idCounter = 0
  await page.route('**/api/diagnostics/**', async (route) => {
    const path = new URL(route.request().url()).pathname.replace(
      '/api/diagnostics',
      '',
    )
    const body = route.request().postDataJSON() as Record<string, unknown>
    posts.push({ path, body })
    if (path === '/settings') {
      if (typeof body.crash_reporting === 'boolean')
        state.crash_reporting = body.crash_reporting
      if (typeof body.usage_statistics === 'boolean') {
        state.usage_statistics = body.usage_statistics
        state.install_id = body.usage_statistics
          ? `id-${++idCounter}`
          : undefined
      }
      state.notice_pending = false
    } else if (path === '/reset-install-id') {
      if (state.usage_statistics) state.install_id = `id-${++idCounter}`
    } else if (path === '/notice-seen') state.notice_pending = false
    else return route.fulfill({ status: 204 })
    await route.fulfill({ json: state })
  })
  await page.route(/\/api\/diagnostics$/, (route) =>
    route.fulfill({ json: state }),
  )
  return { state, posts }
}

test('預設關閉的兩個開關各自獨立並立即儲存', async ({ page }) => {
  const { posts } = await mockDiagnostics(page, { notice_pending: false })
  await page.goto('/')
  await openGeneralSettings(page)
  const section = page.getByRole('region', { name: '診斷與隱私' })
  const crash = section.getByRole('checkbox', { name: '傳送匿名當機報告' })
  const usage = section.getByRole('checkbox', { name: '分享匿名使用統計' })
  await expect(crash).not.toBeChecked()
  await expect(usage).not.toBeChecked()
  await expect(section).toContainText('famo-diagnostics')
  await expect(section.getByText(/安裝 ID：/)).toBeHidden()

  await crash.click()
  await expect(crash).toBeChecked()
  await expect(usage).not.toBeChecked()
  expect(posts.at(-1)).toEqual({
    path: '/settings',
    body: { crash_reporting: true },
  })

  await usage.click()
  await expect(usage).toBeChecked()
  expect(posts.at(-1)).toEqual({
    path: '/settings',
    body: { usage_statistics: true },
  })
  await expect(section.getByText('安裝 ID：id-1')).toBeVisible()
  await section.getByRole('button', { name: '重設安裝 ID' }).click()
  await expect(section.getByText('安裝 ID：id-2')).toBeVisible()

  await usage.click()
  await expect(usage).not.toBeChecked()
  await expect(section.getByText(/安裝 ID：/)).toBeHidden()
  await expect(crash).toBeChecked()

  await page.reload()
  await openGeneralSettings(page)
  await expect(
    page
      .getByRole('region', { name: '診斷與隱私' })
      .getByRole('checkbox', { name: '傳送匿名當機報告' }),
  ).toBeChecked()
})

test('設定了遠端服務時，首次啟動通知只出現一次且不會自動開啟任何選項', async ({
  page,
}) => {
  const { state, posts } = await mockDiagnostics(page)
  await page.goto('/')
  const notice = page.getByRole('region', { name: '診斷通知' })
  await expect(notice).toContainText('預設關閉')
  expect(state.crash_reporting || state.usage_statistics).toBe(false)
  await notice.getByRole('button', { name: '暫時不要' }).click()
  await expect(notice).toBeHidden()
  expect(posts.map(({ path }) => path)).toContain('/notice-seen')
  await page.reload()
  await expect(page.getByRole('region', { name: '診斷通知' })).toBeHidden()
})

test('首次啟動通知可直接前往設定', async ({ page }) => {
  await mockDiagnostics(page)
  await page.goto('/')
  await page
    .getByRole('region', { name: '診斷通知' })
    .getByRole('button', { name: '開啟設定' })
    .click()
  await expect(page.getByRole('region', { name: '診斷與隱私' })).toBeVisible()
  await expect(page.getByRole('region', { name: '診斷通知' })).toBeHidden()
})

test('沒有設定遠端服務的版本不會顯示通知，開關停用並說明不會傳送', async ({
  page,
}) => {
  await page.goto('/')
  await expect(page.getByRole('region', { name: '診斷通知' })).toBeHidden()
  await openGeneralSettings(page)
  const section = page.getByRole('region', { name: '診斷與隱私' })
  await expect(section).toContainText('沒有設定遠端服務')
  for (const name of ['傳送匿名當機報告', '分享匿名使用統計']) {
    const box = section.getByRole('checkbox', { name })
    await expect(box).toBeDisabled()
    await expect(box).not.toBeChecked()
  }
})

test.describe('English', () => {
  test.use({ locale: 'en-US' })
  test('shows English strings', async ({ page }) => {
    await mockDiagnostics(page, { notice_pending: false })
    await page.goto('/')
    await openGeneralSettings(page, 'Settings')
    const section = page.getByRole('region', {
      name: 'Diagnostics and privacy',
    })
    await expect(
      section.getByRole('checkbox', { name: 'Send anonymous crash reports' }),
    ).not.toBeChecked()
    await expect(
      section.getByRole('checkbox', {
        name: 'Share anonymous usage statistics',
      }),
    ).not.toBeChecked()
    await expect(section).toContainText('docs/privacy-diagnostics.md')
  })
})

test('未處理的前端錯誤會轉送到本機後端', async ({ page }) => {
  await page.goto('/')
  const request = page.waitForRequest('**/api/diagnostics/frontend-error')
  await page.evaluate(() => {
    setTimeout(() => {
      throw new TypeError('e2e unhandled error')
    })
  })
  const body = (await request).postDataJSON()
  expect(body.name).toBe('TypeError')
  expect(body.message).toBe('e2e unhandled error')
  expect(Object.keys(body).sort()).toEqual(['message', 'name', 'stack'])

  const rejection = page.waitForRequest('**/api/diagnostics/frontend-error')
  await page.evaluate(() => {
    void Promise.reject(new RangeError('e2e rejected promise'))
  })
  expect((await rejection).postDataJSON().name).toBe('RangeError')
})
