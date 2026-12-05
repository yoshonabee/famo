import { request, type FullConfig } from '@playwright/test'

export const signInCode = 'famo-e2e-sign-in'
export const storageStatePath = 'playwright/.auth/browser.json'

// Sign in once with the server's sign-in link, as a user would from the
// terminal, and share the browser session with every test.
export default async function globalSetup(config: FullConfig) {
  const baseURL = config.projects[0].use.baseURL
  const context = await request.newContext({ baseURL })
  const response = await context.get(`/api/session?code=${signInCode}`, {
    maxRedirects: 0,
  })
  if (response.status() !== 303)
    throw new Error(`Sign-in failed with status ${response.status()}`)
  await context.storageState({ path: storageStatePath })
  await context.dispose()
}
