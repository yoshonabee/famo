import { defineConfig } from '@playwright/test'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { signInCode, storageStatePath } from './e2e/global-setup'
// Workers inherit the runner's environment, so they can reach the same database.
process.env.FAMO_E2E_DB ??= join(tmpdir(), `famo-e2e-${process.pid}.db`)
const db = process.env.FAMO_E2E_DB
export default defineConfig({
  testDir: './e2e',
  testIgnore: '**/sync-*.spec.ts',
  globalSetup: './e2e/global-setup.ts',
  fullyParallel: false,
  workers: 1,
  use: {
    baseURL: 'http://127.0.0.1:8788',
    locale: 'zh-TW',
    trace: 'retain-on-failure',
    storageState: storageStatePath,
  },
  webServer: {
    command: `go run ./cmd/famo -addr 127.0.0.1:8788 -db "${db}"`,
    cwd: '..',
    url: 'http://127.0.0.1:8788/api/health',
    timeout: 120_000,
    reuseExistingServer: false,
    env: { FAMO_SIGN_IN_CODE: signInCode },
  },
})
