import { expect, test, type Page } from '@playwright/test'

type Call = { method: string; args: unknown[] }
type Setup = {
  syncEnabled: boolean
  restoreError?: string
  backups: {
    id: string
    name: string
    size: number
    created_at: string
    app_version: string
  }[]
}

const backups = [
  {
    id: 'newer',
    name: 'famo-backup-20261104-013000.000Z.db',
    size: 184320,
    created_at: '2026-11-04T01:30:00Z',
    app_version: '0.2.0',
  },
  {
    id: 'older',
    name: 'famo-backup-20261020-120000.000Z.db',
    size: 90112,
    created_at: '2026-10-20T12:00:00Z',
    app_version: '',
  },
]

// Replaces the native Google Drive service. No network or real account is used.
async function mockDesktop(page: Page, setup: Setup) {
  await page.addInitScript((setup: Setup) => {
    const calls: Call[] = []
    ;(window as unknown as { driveCalls: Call[] }).driveCalls = calls
    window.__famoDriveBackupBridge = async (method, args) => {
      calls.push({ method, args })
      if (method === 'Connected') return true
      if (method === 'List')
        return { backups: setup.backups, sync_enabled: setup.syncEnabled }
      if (method === 'Restore') {
        await new Promise((resolve) => setTimeout(resolve, 300))
        if (setup.restoreError) throw new Error(setup.restoreError)
        return {
          safety_copy: '/tmp/Famo/famo-before-restore-20261205-103000.db',
          sync_enabled: setup.syncEnabled,
        }
      }
      throw new Error(`unexpected ${method}`)
    }
  }, setup)
}

async function openDialog(page: Page) {
  await page.goto('/')
  await page.getByRole('button', { name: '設定', exact: true }).click()
  const section = page.getByRole('region', { name: 'Google Drive 備份' })
  await section.getByRole('button', { name: '還原…' }).click()
  return page.getByRole('dialog')
}

const driveCalls = (page: Page) =>
  page.evaluate(() => (window as unknown as { driveCalls: Call[] }).driveCalls)

test('lists Drive backups, confirms with the date, and reloads after restoring', async ({
  page,
}) => {
  await page.addInitScript(() => localStorage.setItem('famo.language', 'en'))
  await mockDesktop(page, { backups, syncEnabled: true })
  await page.goto('/')
  await page.getByRole('button', { name: 'Settings', exact: true }).click()
  await page
    .getByRole('region', { name: 'Google Drive backup' })
    .getByRole('button', { name: 'Restore…' })
    .click()
  const dialog = page.getByRole('dialog')
  const list = dialog.getByRole('list', { name: 'Google Drive backups' })
  await expect(list.getByRole('listitem')).toHaveCount(2)
  await expect(list.getByRole('listitem').first()).toContainText('Famo 0.2.0')
  await expect(list.getByRole('listitem').first()).toContainText('180 KB')
  await expect(list.getByRole('listitem').last()).toContainText(
    'Version unknown',
  )

  await dialog
    .getByRole('button', { name: /^Restore the backup from/ })
    .first()
    .click()
  await expect(
    dialog.getByRole('heading', { name: /Restore the backup from .*2026/ }),
  ).toBeVisible()
  await expect(dialog).toContainText('safety copy of your current data')
  await expect(dialog.getByRole('note')).toContainText('Sync is on')
  await expect(dialog.getByRole('note')).toContainText(
    'does not reset the sync position',
  )
  await expect(
    dialog.getByRole('button', { name: 'Back', exact: true }),
  ).toBeVisible()
  await page.screenshot({
    path: test.info().outputPath('drive-restore-confirm.png'),
  })

  await dialog.getByRole('button', { name: 'Restore this backup' }).click()
  await expect(dialog.getByRole('status')).toContainText('Downloading')
  await expect(
    dialog.getByRole('button', { name: 'Restore this backup' }),
  ).toBeDisabled()
  await page.keyboard.press('Escape')
  await expect(dialog).toBeVisible()
  await expect(dialog.getByRole('status').first()).toContainText('Restored')
  await expect(dialog).toContainText(
    'Safety copy: /tmp/Famo/famo-before-restore-20261205-103000.db',
  )
  expect(await driveCalls(page)).toContainEqual({
    method: 'Restore',
    args: ['newer'],
  })
  await dialog.getByRole('button', { name: 'Close' }).first().click()
  await expect(dialog).toBeHidden()
})

test('shows the picked date in zh-TW and explains a newer schema refusal', async ({
  page,
}) => {
  await mockDesktop(page, {
    backups,
    syncEnabled: false,
    restoreError: '[schema_too_new:9:8] raw message',
  })
  const dialog = await openDialog(page)
  await dialog
    .getByRole('button', { name: /^還原 .* 的備份$/ })
    .first()
    .click()
  await expect(
    dialog.getByRole('heading', { name: /^還原 .* 的備份？$/ }),
  ).toBeVisible()
  await expect(dialog.getByRole('note')).toHaveCount(0)
  await page.screenshot({
    path: test.info().outputPath('drive-restore-confirm-zh.png'),
  })
  await dialog.getByRole('button', { name: '還原此備份' }).click()
  await expect(dialog.getByRole('alert')).toContainText('資料庫版本 9')
  await expect(dialog.getByRole('alert')).toContainText('目前的資料沒有變更')
  await dialog.getByRole('button', { name: '返回' }).click()
  await expect(
    dialog.getByRole('list', { name: 'Google Drive 備份' }),
  ).toBeVisible()
})

test('says so when Drive has no Famo backups', async ({ page }) => {
  await mockDesktop(page, {
    backups: [],
    syncEnabled: false,
  })
  const dialog = await openDialog(page)
  await expect(dialog).toContainText('找不到 Famo 建立的備份')
  await dialog.getByRole('button', { name: '關閉' }).first().click()
  await expect(dialog).toBeHidden()
})
