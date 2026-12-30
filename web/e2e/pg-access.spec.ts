// Postgres access from the screen to a connected program: a read connection to
// a base and an app database, both used with node-postgres. It needs a server
// with the separate database roles and `deskdb maintain`, which
// `E2E_PGCONN=1 scripts/e2e.sh` starts.
import { expect, type Page, test } from '@playwright/test'
import pg from 'pg'
import { createTeamBase } from './team-flow'
import { totpCode } from './totp'

const ADMIN = {
  email: 'ada@example.org',
  name: 'Ada Lovelace',
  password: 'correct horse battery staple',
}

/** First-run setup and the admin's second factor, over the API. */
async function setUp(page: Page) {
  const made = await page.request.post('/api/v1/setup', {
    data: { token: process.env.E2E_SETUP_TOKEN, workspaceName: 'Postgres', ...ADMIN },
  })
  expect(made.ok()).toBe(true)
  const started = await page.request.post('/api/v1/auth/two-factor/totp')
  expect(started.ok()).toBe(true)
  const { secret } = (await started.json()) as { secret: string }
  const confirmed = await page.request.post('/api/v1/auth/two-factor/totp/confirm', {
    data: { code: totpCode(secret) },
  })
  expect(confirmed.ok()).toBe(true)
}

/**
 * Signs in with a connection string as the screen shows it, on the server the
 * test can reach. The login is made by `deskdb maintain` a moment after the
 * screen has its password, so the first attempts may be refused.
 */
async function connect(url: string): Promise<pg.Client> {
  const u = new URL(url)
  const [host, port] = (process.env.E2E_PG_SERVER ?? '').split(':')
  let client: pg.Client | undefined
  await expect(async () => {
    client = new pg.Client({
      host,
      port: Number(port),
      database: decodeURIComponent(u.pathname.slice(1)),
      user: decodeURIComponent(u.username),
      password: decodeURIComponent(u.password),
      // The test server has no certificate. An install accepts TLS only.
      ssl: false,
    })
    await client.connect()
  }).toPass({ timeout: 30_000 })
  if (!client) throw new Error('not connected')
  return client
}

/** The connection string on the screen that shows a password once. */
async function shownUrl(page: Page): Promise<string> {
  const code = page.locator('pre code').first()
  await expect(code).toContainText('postgresql://')
  return (await code.textContent()) ?? ''
}

test('a read connection and an app database, made on screen and used with pg', async ({ page }) => {
  test.setTimeout(120_000)
  await setUp(page)

  // The admin switches Postgres access on.
  await page.goto('/admin/app-databases')
  const endpoint = page.getByRole('region', { name: 'Postgres endpoint' })
  await endpoint.getByRole('button', { name: 'Switch on' }).click()
  await expect(endpoint.getByRole('button', { name: 'Switch off logins' })).toBeVisible()

  // A member makes a read connection from the base.
  const base = await createTeamBase(page, 'Postgres base')
  await page.goto(`/bases/${base.baseId}/tables/${base.tableId}`)
  await page.getByRole('button', { name: 'Postgres access' }).click()
  const dialog = page.getByRole('dialog', { name: /Postgres access/ })
  // Unavailable until `deskdb maintain` has said it is there.
  await expect(async () => {
    if (!(await dialog.getByRole('button', { name: 'Create connection' }).isVisible())) {
      await page.reload()
      await page.getByRole('button', { name: 'Postgres access' }).click()
    }
    await expect(dialog.getByRole('button', { name: 'Create connection' })).toBeVisible({
      timeout: 2000,
    })
  }).toPass({ timeout: 30_000 })
  await dialog.getByLabel('Name').fill('Monthly report')
  await dialog.getByRole('button', { name: 'Create connection' }).click()
  const url = await shownUrl(page)

  const reader = await connect(url)
  try {
    const views = await reader.query<{ table_name: string }>(
      'SELECT table_name FROM information_schema.views WHERE table_schema = current_schema()',
    )
    expect(views.rows.length).toBeGreaterThan(0)
    const view = views.rows[0]?.table_name.replaceAll('"', '""')
    const rows = await reader.query(`SELECT * FROM "${view}"`)
    expect(rows.rows.length).toBeGreaterThan(0)
    await expect(reader.query(`DELETE FROM "${view}"`)).rejects.toThrow()
  } finally {
    await reader.end()
  }

  // Closed, the password is gone for good.
  await dialog.getByRole('button', { name: 'I have saved it' }).click()
  await expect(dialog.getByRole('heading', { name: 'Monthly report' })).toBeVisible()
  await expect(dialog.getByText('postgresql://')).toHaveCount(0)
  await dialog.getByRole('button', { name: 'Revoke' }).click()
  await dialog.getByRole('button', { name: 'Yes, continue' }).click()
  await expect(dialog.getByText('No connections yet.')).toBeVisible()

  // An app database: its owner makes a table, then it is dropped by name.
  const name = `e2e_${Date.now().toString(36)}`
  await page.goto('/admin/app-databases')
  await page.getByLabel('Name', { exact: true }).fill(name)
  await page.getByRole('button', { name: 'Create database' }).click()
  const owner = await connect(await shownUrl(page))
  try {
    await owner.query('CREATE TABLE note (body text)')
    await owner.query("INSERT INTO note VALUES ('hello')")
  } finally {
    await owner.end()
  }
  await page.getByRole('button', { name: 'I have saved it' }).click()
  await page.getByRole('button', { name: 'Delete now' }).click()
  const drop = page.getByRole('dialog')
  await drop.getByRole('textbox').fill(`app_${name}`)
  await drop.getByRole('button', { name: 'Delete database' }).click()
  await expect(page.getByText('No app databases yet.')).toBeVisible({ timeout: 30_000 })
})
