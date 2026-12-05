import { expect, request as playwrightRequest, test } from '@playwright/test'
import { execFileSync } from 'node:child_process'

const baseURL = 'http://127.0.0.1:8788'

function createToken(name: string) {
  const output = execFileSync(
    'go',
    [
      'run',
      './cmd/famo',
      'token',
      'create',
      '-db',
      process.env.FAMO_E2E_DB!,
      '--name',
      name,
    ],
    { cwd: '..', encoding: 'utf8' },
  )
  return JSON.parse(output).token as string
}

test('未登入的瀏覽器會看到登入說明，Agent 需要存取權杖', async ({
  browser,
}) => {
  const context = await browser.newContext({
    storageState: { cookies: [], origins: [] },
  })
  const page = await context.newPage()
  await page.goto('/')
  const dialog = page.getByRole('dialog', { name: '請登入 Famo' })
  await expect(dialog).toBeVisible()
  await expect(dialog).toContainText('登入連結')

  const anonymous = await playwrightRequest.newContext({
    baseURL,
    storageState: { cookies: [], origins: [] },
  })
  const response = await anonymous.get('/api/tasks')
  expect(response.status()).toBe(401)
  expect((await response.json()).code).toBe('sign_in_required')
  expect((await anonymous.get('/api/health')).status()).toBe(200)
  await anonymous.dispose()
  await context.close()
})

test('Agent 寫入會顯示來源，設定可查看並撤銷連線', async ({ page }) => {
  test.setTimeout(120_000)
  const name = `Claude Code (MCP) ${Date.now()}`
  const token = createToken(name)
  const agent = await playwrightRequest.newContext({
    baseURL,
    storageState: { cookies: [], origins: [] },
    extraHTTPHeaders: { Authorization: `Bearer ${token}` },
  })
  const created = await agent.post('/api/tasks', {
    data: { title: 'Agent 建立的任務' },
  })
  expect(created.status()).toBe(201)
  const task = await created.json()
  expect(task.agent_write.client_name).toBe(name)
  // Paired tokens cannot change the agent workspace.
  expect(
    (
      await agent.post('/api/agent/workspace', {
        data: { dir: '', prompt: '' },
      })
    ).status(),
  ).toBe(403)

  await page.goto('/')
  await page.getByRole('button', { name: '任務列表', exact: true }).click()
  await page
    .getByRole('button', { name: '任務詳情：Agent 建立的任務', exact: true })
    .click()
  await expect(page.getByRole('dialog')).toContainText(`由 ${name} 更新`)
  await page.keyboard.press('Escape')

  await page.getByRole('button', { name: '設定', exact: true }).click()
  await page
    .getByRole('navigation', { name: '設定分類' })
    .getByRole('button', { name: 'Agents', exact: true })
    .click()
  const connections = page.getByRole('list', { name: '已連線的 Agent' })
  const row = connections.getByRole('listitem').filter({ hasText: name })
  await expect(row).toContainText('讀取、編輯、完成任務')
  await expect(row).toContainText('上次使用')
  await expect(
    connections.getByRole('listitem').filter({ hasText: '網頁瀏覽器' }),
  ).not.toHaveCount(0)
  await row.getByRole('button', { name: `撤銷 ${name}` }).click()
  await row.getByRole('button', { name: '確認撤銷' }).click()
  await expect(row).toHaveCount(0)
  expect((await agent.get('/api/tasks')).status()).toBe(401)
  await agent.dispose()
})
