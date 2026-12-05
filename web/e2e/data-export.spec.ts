import { expect, test, type Page } from '@playwright/test'
import { readFile } from 'node:fs/promises'

async function openLocalData(page: Page) {
  await page.goto('/')
  await page.getByRole('button', { name: '設定', exact: true }).click()
  await page
    .getByRole('navigation', { name: '設定分類' })
    .getByRole('button', { name: '一般', exact: true })
    .click()
  return page.getByRole('region', { name: '本機資料' })
}

test('匯出資料可選擇格式與最近刪除，並下載 JSON 與 CSV', async ({
  page,
  request,
}) => {
  const origin = 'http://127.0.0.1:8788'
  const project = await (
    await request.post(`${origin}/api/projects`, { data: { name: '匯出測試' } })
  ).json()
  const created = await request.post(`${origin}/api/tasks`, {
    data: {
      title: '=SUM(1,1) 匯出，含"引號"',
      description: '第一行\n第二行',
      scheduled_date: '2026-12-05',
      project_id: project.id,
      links: [{ url: 'https://example.com/export' }],
    },
  })
  expect(created.ok()).toBe(true)
  const doomed = await (
    await request.post(`${origin}/api/tasks`, {
      data: { title: '已刪除的匯出任務' },
    })
  ).json()
  await request.post(`${origin}/api/tasks/${doomed.id}/actions`, {
    data: { op: 'delete_item', version: doomed.version },
  })

  const section = await openLocalData(page)
  const open = section.getByRole('button', { name: '匯出資料…' })
  await expect(open).toHaveAccessibleDescription(
    /JSON 是完整備份.*CSV 只含任務/,
  )
  await open.click()
  const dialog = page.getByRole('dialog', { name: '匯出資料' })
  await expect(dialog).toHaveAccessibleDescription(/不含同步設定或憑證/)
  await expect(dialog.getByRole('radio', { name: /^JSON/ })).toBeChecked()
  await page.screenshot({
    path: test.info().outputPath('data-export-dialog.png'),
  })

  // JSON without Recently Deleted.
  let download = page.waitForEvent('download')
  await dialog.getByRole('button', { name: '匯出', exact: true }).click()
  let file = await download
  expect(file.suggestedFilename()).toMatch(
    /^famo-export-\d{4}-\d{2}-\d{2}\.json$/,
  )
  const data = JSON.parse(await readFile((await file.path())!, 'utf8'))
  expect(data).toMatchObject({ format: 'famo-export', version: 1 })
  expect(data.projects.map((p: { name: string }) => p.name)).toContain(
    '匯出測試',
  )
  const titles = data.tasks.map((t: { title: string }) => t.title)
  expect(titles).toContain('=SUM(1,1) 匯出，含"引號"')
  expect(titles).not.toContain('已刪除的匯出任務')
  await expect(dialog).toBeHidden()
  await expect(section.getByRole('status')).toHaveText('已匯出資料。')

  // CSV with Recently Deleted.
  await open.click()
  await expect(section.getByRole('status')).toBeHidden()
  await dialog.getByRole('radio', { name: /^CSV/ }).check()
  await dialog.getByRole('checkbox', { name: '包含最近刪除的任務' }).click()
  download = page.waitForEvent('download')
  await dialog.getByRole('button', { name: '匯出', exact: true }).click()
  file = await download
  expect(file.suggestedFilename()).toMatch(/\.csv$/)
  const csv = await readFile((await file.path())!, 'utf8')
  expect(csv.startsWith('﻿id,title,notes,date,project,')).toBe(true)
  expect(csv).toContain(`"'=SUM(1,1) 匯出，含""引號"""`)
  expect(csv).toContain('已刪除的匯出任務')
  expect(csv).toContain('https://example.com/export')
})

test('匯出失敗時保留對話框並顯示錯誤，可重試', async ({ page }) => {
  let calls = 0
  await page.route('**/api/export?**', async (route) => {
    calls++
    if (calls === 1) {
      await route.fulfill({
        status: 500,
        json: { error: '資料存取失敗，請重試' },
      })
    } else {
      await route.fulfill({
        headers: {
          'Content-Disposition': 'attachment; filename="famo-export-test.json"',
        },
        contentType: 'application/json',
        body: '{}',
      })
    }
  })
  const section = await openLocalData(page)
  await section.getByRole('button', { name: '匯出資料…' }).click()
  const dialog = page.getByRole('dialog', { name: '匯出資料' })
  await dialog.getByRole('button', { name: '匯出', exact: true }).click()
  await expect(dialog.getByRole('alert')).toContainText('匯出失敗')
  const download = page.waitForEvent('download')
  await dialog.getByRole('button', { name: '匯出', exact: true }).click()
  expect((await download).suggestedFilename()).toBe('famo-export-test.json')
  await expect(dialog).toBeHidden()
})

test('英文介面顯示匯出選項', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('famo.language', 'en'))
  await page.goto('/')
  await page.getByRole('button', { name: 'Settings', exact: true }).click()
  await page
    .getByRole('navigation', { name: 'Settings categories' })
    .getByRole('button', { name: 'General', exact: true })
    .click()
  await page
    .getByRole('region', { name: 'Local data' })
    .getByRole('button', { name: 'Export data…' })
    .click()
  const dialog = page.getByRole('dialog', { name: 'Export data' })
  await expect(
    dialog.getByRole('radio', { name: /^CSV: tasks only/ }),
  ).toBeVisible()
  await expect(
    dialog.getByRole('checkbox', { name: 'Include Recently Deleted tasks' }),
  ).toBeVisible()
})
