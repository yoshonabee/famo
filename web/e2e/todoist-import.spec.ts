import {
  expect,
  test,
  type APIRequestContext,
  type Page,
} from '@playwright/test'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { join } from 'node:path'

const fixtures = fileURLToPath(
  new URL('../../internal/importer/testdata', import.meta.url),
)
const home = join(fixtures, 'Home 家庭整修.csv')

type Task = { id: string; title: string; version: number; project_id?: string }
type Project = { id: string; name: string; version: number }

// The e2e server shares one database across specs, so remove what this one made.
async function cleanUp(request: APIRequestContext, projectName: string) {
  const projects = (await (
    await request.get('/api/projects')
  ).json()) as Project[]
  const project = projects.find((p) => p.name === projectName)
  if (!project) return
  const tasks = (await (await request.get('/api/tasks')).json()) as Task[]
  for (const task of tasks.filter((t) => t.project_id === project.id)) {
    await request.post(`/api/tasks/${task.id}/actions`, {
      data: { op: 'delete_item', version: task.version },
    })
  }
  await request.post(`/api/projects/${project.id}/delete`, {
    data: { version: project.version },
  })
}

async function openDialog(page: Page, locale: 'zh-TW' | 'en') {
  await page.goto('/')
  const names =
    locale === 'en'
      ? {
          settings: 'Settings',
          local: 'Local data',
          open: 'Import from Todoist',
        }
      : { settings: '設定', local: '本機資料', open: '從 Todoist 匯入' }
  await page.getByRole('button', { name: names.settings, exact: true }).click()
  const section = page.getByRole('region', { name: names.local })
  await section.getByRole('button', { name: names.open }).click()
  return page.getByRole('dialog', { name: names.open })
}

test('從 Todoist CSV 預覽、匯入，重複匯入不會產生重複任務', async ({
  page,
  request,
}) => {
  const projectName = 'Todoist 匯入測試'
  try {
    const dialog = await openDialog(page, 'zh-TW')
    await expect(dialog).toHaveAccessibleDescription(/Todoist 匯出的 CSV/)
    const preview = dialog.getByRole('button', { name: '預覽', exact: true })
    await expect(preview).toBeDisabled()

    await dialog.getByTestId('todoist-files').setInputFiles([
      {
        name: 'Home 家庭整修.csv',
        mimeType: 'text/csv',
        buffer: readFileSync(home),
      },
      {
        name: 'notes.csv',
        mimeType: 'text/csv',
        buffer: Buffer.from('a,b\n1,2\n'),
      },
    ])
    const files = dialog.getByRole('list', { name: 'CSV 檔案' })
    await expect(files.getByRole('listitem')).toHaveCount(2)
    await dialog.getByRole('radio', { name: '新的 Project' }).check()
    await expect(preview).toBeDisabled()
    await dialog
      .getByRole('textbox', { name: '新 Project 名稱' })
      .fill(projectName)
    await dialog
      .getByRole('combobox', { name: 'Todoist 區段' })
      .selectOption('prefix')
    await preview.click()

    await expect(dialog.getByRole('alert')).toContainText(
      '這不是 Todoist 匯出的 CSV',
    )
    await expect(
      dialog.getByRole('button', { name: '沒有新的任務可匯入' }),
    ).toBeDisabled()
    await dialog.getByRole('button', { name: '返回' }).click()
    await files.getByRole('button', { name: '移除 notes.csv' }).click()
    await expect(files.getByRole('listitem')).toHaveCount(1)
    await dialog.getByRole('button', { name: '預覽', exact: true }).click()

    await expect(dialog.getByRole('status')).toHaveText(
      '新增 8 件，略過 0 件已匯入的任務。',
    )
    await expect(
      dialog.getByText(`將建立：${projectName}`).first(),
    ).toBeVisible()
    const sample = dialog.getByRole('table', { name: '前 8 件任務' })
    await expect(sample.getByRole('row')).toHaveCount(9)
    await expect(
      sample.getByRole('rowheader', {
        name: '[Shopping 採購] 買油漆 (white paint)',
      }),
    ).toBeVisible()
    await expect(sample.getByRole('cell', { name: '2026-12-24' })).toBeVisible()
    await dialog.getByText('警告（1）').click()
    await expect(
      dialog.getByText('日期「next Friday」無法轉成日期，已寫入備註'),
    ).toBeVisible()
    expect(await (await request.get('/api/tasks')).text()).not.toContain(
      'Plan the kitchen budget',
    )

    await dialog.getByRole('button', { name: '匯入 8 件任務' }).click()
    await expect(dialog.getByRole('status')).toContainText(
      '已新增 8 件任務，略過 0 件已匯入的任務。',
    )
    await expect(dialog.getByRole('status')).toContainText(
      `已建立 Project：${projectName}`,
    )
    await dialog.getByRole('button', { name: '完成' }).click()
    await expect(dialog).toBeHidden()

    const projects = (await (
      await request.get('/api/projects')
    ).json()) as Project[]
    const project = projects.find((p) => p.name === projectName)
    expect(project).toBeDefined()
    const tasks = (
      (await (await request.get('/api/tasks')).json()) as Task[]
    ).filter((task) => task.project_id === project!.id)
    expect(tasks.map((task) => task.title)).toContain(
      '[Shopping 採購] 買油漆 (white paint)',
    )
    expect(tasks).toHaveLength(8)

    // Importing the same file again reports duplicates and writes nothing.
    await page
      .getByRole('region', { name: '本機資料' })
      .getByRole('button', { name: '從 Todoist 匯入' })
      .click()
    await dialog.getByTestId('todoist-files').setInputFiles(home)
    await dialog.getByRole('radio', { name: '新的 Project' }).check()
    await dialog
      .getByRole('textbox', { name: '新 Project 名稱' })
      .fill(projectName)
    await dialog.getByRole('button', { name: '預覽', exact: true }).click()
    await expect(dialog.getByRole('status')).toHaveText(
      '新增 0 件，略過 8 件已匯入的任務。',
    )
    await expect(dialog.getByText('已匯入過').first()).toBeVisible()
    await expect(
      dialog.getByRole('button', { name: '沒有新的任務可匯入' }),
    ).toBeDisabled()
    await dialog.getByRole('button', { name: '返回' }).click()
    await dialog.getByRole('button', { name: '取消' }).click()
    await expect(dialog).toBeHidden()
  } finally {
    await cleanUp(request, projectName)
  }
})

test.describe('English', () => {
  test.use({ locale: 'en' })

  test('imports with one Project per file and translated labels', async ({
    page,
    request,
  }) => {
    const projectName = 'recurring'
    try {
      const dialog = await openDialog(page, 'en')
      await dialog
        .getByTestId('todoist-files')
        .setInputFiles(join(fixtures, 'recurring.csv'))
      await expect(
        dialog.getByRole('radio', { name: /One Project per file/ }),
      ).toBeChecked()
      await dialog.getByRole('button', { name: 'Preview', exact: true }).click()
      await expect(dialog.getByRole('status')).toHaveText(
        '5 new, 0 already imported and skipped.',
      )
      await expect(
        dialog.getByText('Repeats: every month').first(),
      ).toBeVisible()
      await dialog.getByRole('button', { name: 'Import 5 tasks' }).click()
      await expect(dialog.getByRole('status')).toContainText(
        'Imported 5 tasks and skipped 0 already imported.',
      )
      await dialog.getByRole('button', { name: 'Done' }).click()
      await expect(dialog).toBeHidden()
      const tasks = (await (await request.get('/api/tasks')).json()) as Task[]
      expect(tasks.some((task) => task.title === 'Pay rent')).toBe(true)
    } finally {
      await cleanUp(request, projectName)
    }
  })
})
