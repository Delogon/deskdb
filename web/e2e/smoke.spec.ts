import { expect, type Page, test } from '@playwright/test'

const ADMIN_NAME = 'Ada Lovelace'
const ADMIN_EMAIL = 'ada@example.org'
const ADMIN_PASSWORD = 'correct horse battery staple'
const WORKSPACE_NAME = 'Smoke Workspace'

function trackPageErrors(page: Page): string[] {
  const errors: string[] = []
  page.on('pageerror', (err) => {
    errors.push(`pageerror: ${err.message}`)
  })
  page.on('console', (msg) => {
    if (msg.type() === 'error') {
      const text = msg.text()
      // Ignore expected 401/403 network logs caused by our negative sign-in test.
      if (text.includes('401') || text.includes('status of 401')) return
      errors.push(`console.error: ${text}`)
    }
  })
  return errors
}

test.describe
  .serial('M0 end-to-end smoke flow', () => {
    test('first-run setup, sign-in/sign-out, session persistence, grid round trip, column resize, and two-tab live sync', async ({
      browser,
    }) => {
      const setupToken = process.env.E2E_SETUP_TOKEN
      expect(setupToken, 'E2E_SETUP_TOKEN must be extracted from server startup logs').toBeTruthy()

      const context = await browser.newContext({ locale: 'en-US' })
      const page = await context.newPage()
      const errors = trackPageErrors(page)

      // 1. First-run /setup using the token printed by the server.
      await page.goto('/')
      await expect(page).toHaveURL(/\/setup$/)
      await expect(page.getByRole('heading', { name: 'Set up Datenbank' })).toBeVisible()

      await page.getByLabel('Setup token').fill(setupToken ?? '')
      await page.getByLabel('Name', { exact: true }).fill(ADMIN_NAME)
      await page.getByLabel('Email address').fill(ADMIN_EMAIL)
      await page.getByLabel('Password').fill(ADMIN_PASSWORD)
      await page.getByLabel('Workspace name').fill(WORKSPACE_NAME)
      await page.getByRole('button', { name: 'Create admin account' }).click()

      await expect(page).toHaveURL(/\/$/)
      await expect(page.getByRole('heading', { name: 'Bases' })).toBeVisible()
      await expect(page.getByRole('main').getByText(WORKSPACE_NAME)).toBeVisible()

      // Setup route is closed once an admin exists.
      await page.goto('/setup')
      await expect(page).toHaveURL(/\/$/)

      // 2. Session persists across reload, sign-out works, and sign-in restores session.
      await page.reload()
      await expect(page).toHaveURL(/\/$/)
      await expect(page.getByRole('heading', { name: 'Bases' })).toBeVisible()

      await page.getByRole('button', { name: 'Sign out' }).click()
      await expect(page).toHaveURL(/\/sign-in$/)

      await page.getByLabel('Email address').fill(ADMIN_EMAIL)
      await page.getByLabel('Password').fill('wrong password value')
      await page.getByRole('button', { name: 'Sign in' }).click()
      await expect(page.getByRole('alert')).toBeVisible()

      await page.getByLabel('Password').fill(ADMIN_PASSWORD)
      await page.getByRole('button', { name: 'Sign in' }).click()
      await expect(page).toHaveURL(/\/$/)
      await expect(page.getByRole('heading', { name: 'Bases' })).toBeVisible()

      await page.reload()
      await expect(page.getByRole('heading', { name: 'Bases' })).toBeVisible()

      // 3. Create a base, open default table, add record, edit text cell via keyboard, resize column, reload.
      await page.getByRole('button', { name: 'New base' }).first().click()
      const baseDialog = page.locator('dialog[open]')
      await expect(baseDialog).toBeVisible()
      await baseDialog.getByLabel('Base name').fill('M0 Smoke Base')
      await baseDialog.getByRole('button', { name: 'Create' }).click()

      await expect(page).toHaveURL(/\/bases\//)
      await expect(page.getByRole('table')).toBeVisible()

      // Both toolbar and bottom inline Add record controls are discoverable.
      const toolbarAddRecord = page.locator('[data-toolbar-add-record="true"]')
      const inlineAddRecord = page.locator('[data-grid-add-row="true"]')
      await expect(toolbarAddRecord).toBeVisible()
      await expect(inlineAddRecord).toBeVisible()

      // Add first record and edit primary text cell via keyboard.
      await toolbarAddRecord.click()
      const firstCell = page.locator('[data-grid-cell="0:0"]')
      await expect(firstCell).toBeVisible()

      await firstCell.click()
      await firstCell.press('Enter')
      const cellInput = page.getByLabel('Edit cell value')
      await expect(cellInput).toBeVisible()
      await cellInput.fill('First persisted record')
      const patchPromise = page.waitForResponse(
        (res) =>
          res.url().includes('/records') &&
          res.request().method() === 'PATCH' &&
          res.status() === 200,
      )
      await cellInput.press('Enter')
      await patchPromise
      await expect(firstCell).toContainText('First persisted record')

      // Resize the first column by dragging its right-edge handle and verify persistence across reload.
      const firstHeader = page.locator('th[data-grid-header]').first()
      const headerBefore = await firstHeader.boundingBox()
      expect(headerBefore).not.toBeNull()

      const firstHandle = firstHeader.locator('[data-resize-handle]')
      const handleBox = await firstHandle.boundingBox()
      expect(handleBox).not.toBeNull()

      if (handleBox) {
        const viewUpdatePromise = page.waitForResponse(
          (res) =>
            res.url().includes('/api/v1/views/') &&
            res.request().method() === 'PATCH' &&
            res.status() === 200,
        )
        await page.mouse.move(handleBox.x + handleBox.width / 2, handleBox.y + handleBox.height / 2)
        await page.mouse.down()
        await page.mouse.move(
          handleBox.x + handleBox.width / 2 + 90,
          handleBox.y + handleBox.height / 2,
          { steps: 5 },
        )
        await page.mouse.up()
        await viewUpdatePromise
      }

      const headerAfterDrag = await firstHeader.boundingBox()
      expect(headerAfterDrag).not.toBeNull()
      if (headerBefore && headerAfterDrag) {
        expect(headerAfterDrag.width).toBeGreaterThan(headerBefore.width + 60)
      }

      // Reload and verify both record value and resized column width persisted.
      await page.reload()
      await expect(page.locator('[data-grid-cell="0:0"]')).toContainText('First persisted record')
      const headerAfterReload = await page.locator('th[data-grid-header]').first().boundingBox()
      expect(headerAfterReload).not.toBeNull()
      if (headerAfterDrag && headerAfterReload) {
        expect(Math.abs(headerAfterReload.width - headerAfterDrag.width)).toBeLessThanOrEqual(4)
      }

      // 4. Verify live sync between two browser tabs on the same table.
      const tableUrl = page.url()
      const page2 = await context.newPage()
      const errors2 = trackPageErrors(page2)
      await page2.goto(tableUrl)

      await expect(page2.locator('[data-grid-cell="0:0"]')).toContainText('First persisted record')
      await expect(page.getByText('Live', { exact: true })).toBeVisible()
      await expect(page2.getByText('Live', { exact: true })).toBeVisible()

      // Create and edit a second record in tab 1; tab 2 must update without reload.
      await page.locator('[data-grid-add-row="true"]').click()
      const secondCell = page.locator('[data-grid-cell="1:0"]')
      await expect(secondCell).toBeVisible()
      await secondCell.click()
      await secondCell.press('Enter')
      const secondInput = page.getByLabel('Edit cell value')
      await secondInput.fill('Synced across tabs')
      const patch2 = page.waitForResponse(
        (res) =>
          res.url().includes('/records') &&
          res.request().method() === 'PATCH' &&
          res.status() === 200,
      )
      await secondInput.press('Enter')
      await patch2

      await expect(page2.locator('[data-grid-cell="1:0"]')).toContainText('Synced across tabs')

      // Verify /metrics responds on dev server as well.
      const metricsRes = await page.request.get('/metrics')
      expect(metricsRes.status()).toBe(200)
      const metricsText = await metricsRes.text()
      expect(metricsText).toContain('datenbank_http_requests_total')
      expect(metricsText).toContain('datenbank_db_pool_max_conns')
      expect(metricsText).toContain('datenbank_realtime_connections')

      expect(errors, `Unexpected console/page errors on tab 1:\n${errors.join('\n')}`).toEqual([])
      expect(errors2, `Unexpected console/page errors on tab 2:\n${errors2.join('\n')}`).toEqual([])

      await context.close()
    })
  })
