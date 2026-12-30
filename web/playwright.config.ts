import { defineConfig, devices } from '@playwright/test'

const baseURL = process.env.E2E_BASE_URL || 'http://localhost:8097'

export default defineConfig({
  testDir: './e2e',
  fullyParallel: false,
  workers: 1,
  forbidOnly: Boolean(process.env.CI),
  retries: process.env.CI ? 1 : 0,
  timeout: 45_000,
  expect: {
    timeout: 10_000,
  },
  reporter: process.env.CI ? [['github'], ['list']] : [['list']],
  use: {
    baseURL,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    locale: 'en-US',
  },
  // Postgres access needs a server of its own, with the separate database roles
  // and `deskdb maintain` (scripts/e2e.sh with E2E_PGCONN).
  projects: process.env.E2E_PGCONN
    ? [{ name: 'pgconn', testMatch: /pg-access\.spec\.ts/, use: { ...devices['Desktop Chrome'] } }]
    : [
        {
          name: 'chromium',
          testIgnore: /(a11y|page-editor|pg-access)\.spec\.ts/,
          use: { ...devices['Desktop Chrome'] },
        },
        {
          // The accessibility checks and the page editor's flow sign in as the
          // administrator that the smoke flow of the chromium project creates,
          // so they run after it.
          name: 'a11y',
          testMatch: /(a11y|page-editor)\.spec\.ts/,
          dependencies: ['chromium'],
          use: { ...devices['Desktop Chrome'] },
        },
      ],
})
