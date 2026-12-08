import { type BrowserContext, expect, type Page, test } from '@playwright/test'
import { verifyAutomations } from './automations'
import { watchCspViolations } from './csp'
import { verifyLinkedCalculations } from './linked-calculations'

import { verifyPublicSharing } from './public-sharing'
import { awayFromStepEdge, totpCode } from './totp'
import { verifyPasskeys } from './two-factor'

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
      // The editing recovery test deliberately rejects its first save attempts.
      if (text.includes('status of 422') && msg.location().url.endsWith('/records')) return
      errors.push(`console.error: ${text}`)
    }
  })
  return errors
}

/**
 * Paces the API requests of a smoke flow within the standard server request
 * budget. The requests of every page in the context take turns, so a flow of
 * many small steps stays under the limit.
 */
async function paceApiRequests(context: BrowserContext) {
  let nextRequestAt = 0
  await context.route('**/api/v1/**', async (route) => {
    const now = Date.now()
    const at = Math.max(now, nextRequestAt)
    nextRequestAt = at + 55
    if (at > now) await new Promise((resolve) => setTimeout(resolve, at - now))
    await route.continue()
  })
}

test.describe
  .serial('M0 end-to-end smoke flow', () => {
    // The flow performs the first-run setup of a fresh database. A retry would
    // run against the initialized database and fail at its first assertion, so
    // a failure is reported from the attempt that shows what went wrong.
    test.describe.configure({ retries: 0 })

    test('first-run setup, sign-in/sign-out, session persistence, grid round trip, column resize, and two-tab live sync', async ({
      browser,
    }) => {
      // One cumulative flow of more than twenty steps, each waiting for its
      // requests and for the live updates in a second tab. It takes about
      // seventy seconds locally and up to three times that on a shared CI
      // runner.
      test.setTimeout(240_000)
      const setupToken = process.env.E2E_SETUP_TOKEN
      expect(setupToken, 'E2E_SETUP_TOKEN must be extracted from server startup logs').toBeTruthy()

      // Every context of the flow, including the sharing and team steps, is
      // watched: a blocked inline style or script fails the run.
      const cspViolations = watchCspViolations(browser)
      const context = await browser.newContext({ locale: 'en-US' })
      await paceApiRequests(context)
      const page = await context.newPage()
      const errors = trackPageErrors(page)

      // 1. First-run /setup using the token printed by the server.
      await page.goto('/')
      await expect(page).toHaveURL(/\/setup$/)
      await expect(page.getByRole('heading', { name: 'Set up DeskDB' })).toBeVisible()

      await page.getByLabel('Setup token').fill(setupToken ?? '')
      await page.getByLabel('Name', { exact: true }).fill(ADMIN_NAME)
      await page.getByLabel('Email address').fill(ADMIN_EMAIL)
      await page.getByLabel('Password').fill(ADMIN_PASSWORD)
      await page.getByLabel('Workspace name').fill(WORKSPACE_NAME)
      await page.getByRole('button', { name: 'Create admin account' }).click()

      // The second step of setup (M5-S11): the admin enrols an authenticator app
      // and saves the recovery codes, which are shown once. Setup cannot go on
      // before that.
      await expect(page.getByRole('heading', { name: 'Protect the admin account' })).toBeVisible()
      const continueToKit = page.getByRole('button', { name: 'Continue to the recovery kit' })
      await expect(continueToKit).toBeDisabled()
      await page.getByRole('button', { name: 'Set up', exact: true }).click()
      const totpKey = (await page.locator('code').first().textContent()) ?? ''
      expect(totpKey, 'the authenticator app shows its key').toMatch(/^[A-Z2-7]{16,}$/)
      await awayFromStepEdge()
      await page.getByLabel('Six-digit code').fill(totpCode(totpKey, -1))
      await page.getByRole('button', { name: 'Turn on', exact: true }).click()
      const setupCodes = page.getByRole('list', { name: 'Recovery codes' })
      await expect(setupCodes.getByRole('listitem')).toHaveCount(10)
      // The recovery codes have to be saved before the next step opens.
      await expect(continueToKit).toBeDisabled()
      await page.getByRole('button', { name: 'I saved them' }).click()
      await expect(continueToKit).toBeEnabled()
      await continueToKit.click()

      // The last step of setup: save the recovery kit and confirm it with its check code.
      await expect(page.getByRole('heading', { name: 'Save your recovery kit' })).toBeVisible()
      const kitText = await page.getByLabel('Recovery kit').inputValue()
      const checkCode = /Check code:\s*([0-9A-Z]{4}-[0-9A-Z]{4})/.exec(kitText)?.[1]
      expect(checkCode, 'the kit names its check code').toBeTruthy()
      const download = page.waitForEvent('download')
      await page.getByRole('button', { name: 'Download the kit' }).click()
      await download
      await page.getByLabel('Check code from the kit').fill(checkCode ?? '')
      await page.getByRole('button', { name: 'I saved the kit' }).click()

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
      await page.getByRole('button', { name: 'Sign in', exact: true }).click()
      await expect(page.getByRole('alert')).toBeVisible()

      await page.getByLabel('Password').fill(ADMIN_PASSWORD)
      await page.getByRole('button', { name: 'Sign in', exact: true }).click()
      // The admin has a second factor now, so the password alone is not enough.
      await expect(page.getByRole('heading', { name: 'Confirm it is you' })).toBeVisible()
      await awayFromStepEdge()
      await page.getByLabel('Code from your authenticator app').fill(totpCode(totpKey, 1))
      await page.getByRole('button', { name: 'Verify' }).click()
      await expect(page).toHaveURL(/\/$/)
      await expect(page.getByRole('heading', { name: 'Bases' })).toBeVisible()

      await page.reload()
      await expect(page.getByRole('heading', { name: 'Bases' })).toBeVisible()

      // The rest of the flow, and the checks that follow it, sign in with the
      // password alone, which needs no code. The admin turns the requirement
      // off in the admin panel (M5-S11) and removes the authenticator app.
      await page.goto('/admin/security')
      await expect(page.getByRole('heading', { name: 'Sign-in security' })).toBeVisible()
      await page.getByLabel(/Instance admins must use a second factor/).uncheck()
      await page.getByRole('button', { name: 'Save', exact: true }).click()
      await expect(page.getByText('Saved.')).toBeVisible()
      await page.goto('/')
      await page.getByRole('button', { name: /, Account$/ }).click()
      const accountDialog = page.getByRole('dialog', { name: 'Account' })
      await accountDialog.getByRole('button', { name: 'Remove the authenticator app' }).click()
      await expect(accountDialog.getByRole('button', { name: 'Set up', exact: true })).toBeVisible()
      await accountDialog.getByRole('button', { name: 'Close' }).click()

      // 3. Create a base. Its address is its overview, which lists the first
      //    table with its views; a view opens the table at that view.
      await page.getByRole('button', { name: 'New base' }).first().click()
      const baseDialog = page.locator('dialog[open]')
      await expect(baseDialog).toBeVisible()
      await baseDialog.getByLabel('Base name').fill('M0 Smoke Base')
      await baseDialog.getByRole('button', { name: 'Create' }).click()

      await expect(page).toHaveURL(/\/bases\/[0-9a-f-]{36}$/)
      await expect(page.getByRole('heading', { name: 'M0 Smoke Base', exact: true })).toBeVisible()
      await expect(page.getByRole('link', { name: 'Open Table 1', exact: true })).toBeVisible()
      await page.getByRole('link', { name: 'Grid', exact: true }).click()
      await expect(page).toHaveURL(/\/tables\/[0-9a-f-]{36}\/views\/[0-9a-f-]{36}$/)
      await expect(page.getByRole('grid')).toBeVisible()
      const firstTableURL = page.url()
      const firstTableId = new URL(firstTableURL).pathname.split('/')[4]
      expect(firstTableId).toMatch(/^[0-9a-f-]{36}$/)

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

      await test.step('Create an option inline and merge it into an existing choice', async () => {
        await page.getByRole('button', { name: 'Add field', exact: true }).first().click()
        const modal = page.getByRole('dialog')
        await modal.getByLabel('Field name').fill('Stage')
        await modal.getByRole('button', { name: 'Single select', exact: true }).click()
        await modal.getByLabel('New option name').fill('Backlog')
        await modal.getByRole('button', { name: 'Add', exact: true }).click()
        await modal.getByRole('button', { name: 'Create', exact: true }).click()
        await expect(modal).toBeHidden()

        const stageColumn = page.getByRole('columnheader', { name: /Stage/ })
        const columnIndex = await stageColumn.getAttribute('aria-colindex')
        const record = (tab: Page) =>
          tab.getByRole('row').filter({ hasText: 'First persisted record' })
        const stageCell = record(page).locator(`td[aria-colindex="${columnIndex}"]`)
        const otherStageCell = record(page2).locator(`td[aria-colindex="${columnIndex}"]`)
        await stageCell.dblclick()
        const picker = page.getByRole('dialog', { name: 'Select Stage' })
        await picker.getByLabel('Filter Stage').fill('Triage')
        await picker.getByRole('button', { name: /Create .*Triage/ }).click()
        await expect(stageCell).toHaveText('Triage')
        await expect(otherStageCell).toHaveText('Triage')

        await page.getByRole('button', { name: 'Field options for Stage' }).click()
        await page.getByRole('menuitem', { name: 'Edit field' }).click()
        await modal.getByRole('button', { name: 'Merge options…' }).click()
        await modal.getByRole('checkbox', { name: 'Triage' }).check()
        await modal.getByLabel('Target option').selectOption({ label: 'Backlog' })
        await modal.getByRole('button', { name: 'Merge', exact: true }).click()
        await expect(modal.getByLabel('Target option')).toBeHidden()
        await modal.getByRole('button', { name: 'Save', exact: true }).click()
        await expect(modal).toBeHidden()
        await expect(stageCell).toHaveText('Backlog')
        await expect(otherStageCell).toHaveText('Backlog')
      })

      await test.step('Preview, cancel, and confirm a lossy field conversion', async () => {
        const firstNote = page.locator('[data-grid-cell="0:1"]')
        const secondNote = page.locator('[data-grid-cell="1:1"]')
        for (const [cell, value] of [
          [firstNote, '42'],
          [secondNote, 'unknown'],
        ] as const) {
          await cell.dblclick()
          const input = page.getByRole('textbox', { name: 'Edit Notes' })
          await input.fill(value)
          const save = page.waitForResponse(
            (res) =>
              res.url().includes('/records') && res.request().method() === 'PATCH' && res.ok(),
          )
          await input.press('Control+Enter')
          await save
        }

        const modal = page.getByRole('dialog')
        const startPreview = async () => {
          await modal.getByRole('button', { name: 'Change type' }).click()
          await modal.getByLabel('New field type').selectOption({ label: 'Number' })
          await modal.getByRole('button', { name: 'Preview conversion' }).click()
          await expect(modal.getByText('This will clear the value in one record.')).toBeVisible()
          await expect(modal.getByRole('table', { name: 'Example values' })).toContainText(
            'unknown',
          )
        }

        await page.getByRole('button', { name: 'Field options for Notes' }).click()
        await page.getByRole('menuitem', { name: 'Edit field' }).click()
        await startPreview()
        await modal.getByRole('button', { name: 'Cancel' }).click()
        await expect(modal.getByText('Long text', { exact: true })).toBeVisible()
        await expect(secondNote).toContainText('unknown')
        await startPreview()
        await modal.getByRole('button', { name: 'Confirm type change' }).click()
        await expect(modal).toBeHidden()
        await expect(firstNote).toHaveText('42')
        await expect(secondNote).toHaveText('')
        await expect(page2.locator('[data-grid-cell="1:1"]')).toHaveText('')
      })

      await test.step('Keep columns pinned and persist the view layout', async () => {
        await page.setViewportSize({ width: 850, height: 720 })
        const scroller = page.locator('[data-grid-scroll]')
        const name = page.getByRole('columnheader', { name: /Field options for Name/ })
        const notes = page.getByRole('columnheader', { name: /Field options for Notes/ })
        const status = page.getByRole('columnheader', { name: /Field options for Status/ })
        const firstBodyCell = page.locator('[data-grid-cell="0:0"]')
        const height = page.getByLabel('Row height')
        const frozen = page.getByLabel('Frozen columns')
        // Both selects live in the "View settings" popover.
        const openSettings = () => page.getByRole('button', { name: 'View settings' }).click()
        const closeSettings = () => page.keyboard.press('Escape')
        const firstRow = page.locator('tbody tr[aria-rowindex="2"]')

        await expect(name).toHaveAttribute('data-grid-pinned', 'true')
        const nameX = (await name.boundingBox())?.x
        const firstBodyCellX = (await firstBodyCell.boundingBox())?.x
        await scroller.evaluate((el) => {
          el.scrollLeft = el.scrollWidth
        })
        await expect.poll(() => scroller.evaluate((el) => el.scrollLeft)).toBeGreaterThan(150)
        await expect.poll(async () => (await name.boundingBox())?.x).toBe(nameX)
        await expect.poll(async () => (await firstBodyCell.boundingBox())?.x).toBe(firstBodyCellX)
        await scroller.evaluate((el) => {
          el.scrollLeft = 0
        })

        await openSettings()
        await frozen.selectOption('2')
        await expect(height).toBeEnabled()
        await height.selectOption('extraTall')
        await expect(frozen).toBeEnabled()
        await closeSettings()
        await expect(notes).toHaveAttribute('data-grid-pinned', 'true')
        await expect.poll(async () => (await firstRow.boundingBox())?.height).toBe(96)

        const from = await notes.boundingBox()
        const to = await status.boundingBox()
        if (!from || !to) throw new Error('Expected the Notes and Status headers')
        await page.mouse.move(from.x + 20, from.y + from.height / 2)
        await page.mouse.down()
        await page.mouse.move(to.x + to.width * 0.7, to.y + to.height / 2, { steps: 8 })
        await page.mouse.up()
        await expect(notes).toHaveAttribute('aria-colindex', '4')
        await expect(status).toHaveAttribute('aria-colindex', '3')

        await page.reload()
        await openSettings()
        await expect(height).toHaveValue('extraTall')
        await expect(frozen).toHaveValue('2')
        await closeSettings()
        await expect(status).toHaveAttribute('data-grid-pinned', 'true')
        await expect.poll(async () => (await firstRow.boundingBox())?.height).toBe(96)
      })

      await test.step('Paste spreadsheet rows and fill a series without rounding numbers', async () => {
        await page.setViewportSize({ width: 1280, height: 900 })
        const firstNote = page.locator('[data-grid-cell="0:2"]')
        const secondNote = page.locator('[data-grid-cell="1:2"]')
        const fourthNote = page.locator('[data-grid-cell="3:2"]')
        const paste = async (target: ReturnType<Page['locator']>, text: string) => {
          await target.evaluate((element, payload) => {
            const data = new DataTransfer()
            data.setData('text/plain', payload)
            element.dispatchEvent(
              new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
            )
          }, text)
        }

        await paste(firstNote, '9007199254740993\n9007199254740994')
        await expect(firstNote).toHaveText('9007199254740993')
        await expect(secondNote).toHaveText('9,007,199,254,740,994')
        await expect(page2.locator('[data-grid-cell="1:2"]')).toHaveText('9,007,199,254,740,994')

        await paste(page.locator('[data-grid-add-row="true"]'), 'Pasted record A\nPasted record B')
        await expect(page.getByRole('gridcell', { name: 'Pasted record B' })).toBeVisible()

        await firstNote.click()
        await firstNote.press('Shift+ArrowDown')
        const handle = secondNote.locator('[data-grid-fill-handle]')
        const from = await handle.boundingBox()
        const to = await fourthNote.boundingBox()
        if (!from || !to) throw new Error('Expected fill handle and destination')
        await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2)
        await page.mouse.down()
        await page.mouse.move(to.x + to.width / 2, to.y + to.height / 2, { steps: 8 })
        await page.mouse.up()
        await expect(fourthNote).toHaveText('9,007,199,254,740,996')
        await expect(page2.locator('[data-grid-cell="3:2"]')).toHaveText('9,007,199,254,740,996')
      })

      await test.step('Apply bulk actions to a Shift-selected row range', async () => {
        await page.bringToFront()
        await context.grantPermissions(['clipboard-read', 'clipboard-write'])
        await page.getByRole('checkbox', { name: 'Select row 1', exact: true }).click()
        await page
          .getByRole('checkbox', { name: 'Select row 2', exact: true })
          .click({ modifiers: ['Shift'] })
        const actions = page.getByRole('region', { name: 'Selected record actions' })
        await expect(actions.getByText('2 selected')).toBeVisible()

        await actions.getByRole('button', { name: 'Copy rows' }).click()
        await expect
          .poll(() => page.evaluate(() => navigator.clipboard.readText()))
          .toContain('First persisted record')
        await expect
          .poll(() => page.evaluate(() => navigator.clipboard.readText()))
          .toContain('9007199254740993')

        const modal = page.getByRole('dialog')
        await actions.getByRole('button', { name: 'Set field value' }).click()
        await modal.getByLabel('Field name').selectOption({ label: 'Notes' })
        await modal.getByLabel('Value', { exact: true }).fill('314')
        await modal.getByRole('button', { name: 'Apply' }).click()
        await expect(modal).toBeHidden()
        await expect(page2.locator('[data-grid-cell="0:2"]')).toHaveText('314')
        await expect(page2.locator('[data-grid-cell="1:2"]')).toHaveText('314')

        await actions.getByRole('button', { name: 'Paste into selection' }).click()
        await modal.getByLabel('Spreadsheet cells').fill('Bulk A\nBulk B')
        await modal.getByRole('button', { name: 'Apply' }).click()
        await expect(modal).toBeHidden()
        await expect(page.getByRole('gridcell', { name: 'Bulk A', exact: true })).toBeVisible()
        await expect(page.getByRole('gridcell', { name: 'Bulk B', exact: true })).toBeVisible()

        await actions.getByRole('button', { name: 'Duplicate', exact: true }).click()
        await expect(page.getByRole('gridcell', { name: 'Bulk A', exact: true })).toHaveCount(2)
        await expect(page.getByRole('gridcell', { name: 'Bulk B', exact: true })).toHaveCount(2)
        await actions.getByRole('button', { name: 'Delete selected' }).click()
        await expect(actions).toBeHidden()
        await expect(page.getByRole('gridcell', { name: 'Bulk A', exact: true })).toHaveCount(1)
        await expect(page2.getByRole('gridcell', { name: 'Bulk B', exact: true })).toHaveCount(1)
      })

      await test.step('Search, filter, sort, and hide fields through the saved view', async () => {
        await page.locator('[data-grid-cell="0:0"]').press('Control+f')
        const search = page.getByRole('searchbox', { name: 'Search records' })
        await expect(search).toBeFocused()
        await search.fill('Bulk')
        await expect(
          page
            .getByRole('gridcell', { name: 'Bulk A', exact: true })
            .and(page.locator('[data-grid-search-match="true"]')),
        ).toHaveCount(1)
        await expect(page.getByRole('gridcell', { name: 'Pasted record A' })).toHaveCount(0)
        await page.reload()
        await expect(search).toHaveValue('Bulk')
        await page.getByRole('button', { name: 'Clear and close search' }).click()
        await expect(page.getByRole('gridcell', { name: 'Pasted record A' })).toBeVisible()

        await page.getByRole('button', { name: /^Filters/ }).click()
        const filters = page.getByRole('region', { name: 'Filters' })
        await filters.getByRole('button', { name: 'Add condition' }).click()
        await filters.getByLabel('Value', { exact: true }).fill('Bulk')
        await filters.getByRole('button', { name: 'Add group' }).click()
        await filters.getByLabel('Match conditions').nth(1).selectOption('or')
        await filters.getByRole('button', { name: 'Add condition' }).first().click()
        await filters.getByLabel('Value', { exact: true }).nth(1).fill('A')
        await filters.getByRole('button', { name: 'Add condition' }).first().click()
        await filters.getByLabel('Value', { exact: true }).nth(2).fill('Z')
        await expect(page.getByRole('gridcell', { name: 'Bulk A', exact: true })).toBeVisible()
        await expect(page.getByRole('gridcell', { name: 'Bulk B', exact: true })).toHaveCount(0)

        await page.reload()
        await expect(page.getByRole('gridcell', { name: 'Bulk A', exact: true })).toBeVisible()
        await expect(page.getByRole('gridcell', { name: 'Bulk B', exact: true })).toHaveCount(0)
        await page.getByRole('button', { name: /^Filters/ }).click()
        await filters.getByRole('button', { name: 'Remove group' }).click()
        await filters.getByRole('button', { name: 'Remove condition' }).click()
        await expect(page.getByRole('gridcell', { name: 'Pasted record A' })).toBeVisible()

        await page.getByRole('button', { name: /^Sort/ }).click()
        const sort = page.getByRole('region', { name: 'Sort' })
        await sort.getByLabel('Add a sort field').selectOption({ label: 'Name' })
        await sort.getByLabel('Sort direction').selectOption('desc')
        await sort.getByLabel('Add a sort field').selectOption({ label: 'Notes' })
        await expect(page.locator('[data-grid-cell="0:0"]')).toHaveText('Pasted record B')

        await page.getByRole('button', { name: /^Fields/ }).click()
        const fields = page.getByRole('region', { name: 'Fields' })
        await fields.getByRole('searchbox', { name: 'Find fields' }).fill('Notes')
        await fields.getByRole('checkbox', { name: 'Notes' }).click()
        await expect(fields.getByRole('checkbox', { name: 'Notes' })).not.toBeChecked()
        await expect(
          page.getByRole('columnheader', { name: /Field options for Notes/ }),
        ).toHaveCount(0)
        await page.reload()
        await expect(page.locator('[data-grid-cell="0:0"]')).toHaveText('Pasted record B')
        await page.getByRole('button', { name: /^Fields/ }).click()
        await expect(fields.getByRole('checkbox', { name: 'Notes' })).not.toBeChecked()
      })

      await test.step('Group the grid by two fields and add a record inside a group', async () => {
        const groupButton = page.getByRole('button', { name: /^Group/ })
        const grouping = page.getByRole('region', { name: 'Group' })
        await groupButton.click()
        await grouping.getByLabel('Add a grouping field').selectOption({ label: 'Stage' })
        await grouping.getByLabel('Add a grouping field').selectOption({ label: 'Notes' })
        const backlog = page.getByRole('button', { name: 'Collapse Stage group Backlog' })
        await expect(backlog).toBeVisible()
        await expect(
          page.getByRole('button', { name: 'Collapse Notes group 314' }).first(),
        ).toBeVisible()
        await grouping.getByLabel('Group order').first().selectOption('desc')
        // The panel opens over the top rows of the grid, so it is closed
        // before the grid itself is used.
        await groupButton.click()
        await expect(grouping).toBeHidden()
        await backlog.click()
        await expect(page.getByRole('gridcell', { name: 'Bulk A', exact: true })).toHaveCount(0)
        await page.getByRole('button', { name: 'Expand Stage group Backlog' }).click()
        await expect(page.getByRole('gridcell', { name: 'Bulk A', exact: true })).toBeVisible()

        const groupHeader = page.locator('[data-grid-group]').filter({ has: backlog })
        await page.getByRole('button', { name: 'Add record to Stage group Backlog' }).click()
        await expect(groupHeader.getByText('2 records', { exact: true })).toBeAttached()
        await expect(page.getByRole('gridcell', { name: 'Backlog', exact: true })).toHaveCount(2)

        await groupButton.click()
        await grouping.getByRole('button', { name: 'Collapse all' }).click()
        await expect(page.locator('[data-grid-cell]')).toHaveCount(0)
        await grouping.getByRole('button', { name: 'Expand all' }).click()
        await expect(page.getByRole('gridcell', { name: 'Bulk A', exact: true })).toBeVisible()

        await page.reload()
        await expect(backlog).toBeVisible()
        await groupButton.click()
        await expect(grouping.getByLabel('Group order').first()).toHaveValue('desc')
      })

      await test.step('Color grid rows and cells and summarize the full filtered view', async () => {
        await page.getByRole('button', { name: /^Fields/ }).click()
        await page
          .getByRole('region', { name: 'Fields' })
          .getByRole('button', { name: 'Show all' })
          .click()
        const summaries = page.getByRole('region', { name: 'Column summaries' })
        const notesSummary = summaries.getByLabel('Summary for Notes')
        await notesSummary.selectOption('sum')
        await expect(summaries.getByText('18014398509482619', { exact: true })).toBeVisible()

        await page.getByRole('button', { name: 'Search records', exact: true }).click()
        await page.getByRole('searchbox', { name: 'Search records' }).fill('Bulk')
        await expect(summaries.getByText('628', { exact: true })).toBeVisible()
        await page.getByRole('button', { name: 'Clear and close search' }).click()

        await page.getByRole('button', { name: /^Color/ }).click()
        const colors = page.getByRole('region', { name: 'Color' })
        await colors.getByLabel('Row color from an option').selectOption({ label: 'Stage' })
        const coloredRow = (name: string) =>
          page.locator('tbody tr[data-grid-row-color]').filter({
            has: page.getByRole('gridcell', { name, exact: true }),
          })
        await expect(coloredRow('Bulk A')).toHaveAttribute('data-grid-row-color', '#3b6ded')

        await colors.getByRole('button', { name: 'Add rule' }).click()
        await colors.getByLabel('Color target').selectOption({ label: 'Notes' })
        await colors.getByRole('button', { name: 'Red', exact: true }).click()
        await colors.getByRole('button', { name: 'Add condition' }).click()
        await colors.getByLabel('Value', { exact: true }).fill('Bulk B')
        await colors.getByRole('button', { name: 'Save', exact: true }).click()
        const coloredCell = page.locator('[data-grid-cell-color="#da3636"]')
        await expect(coloredCell).toHaveText('314')
        await page.reload()
        await expect(coloredCell).toHaveText('314')
        await expect(notesSummary).toHaveValue('sum')
        await expect(summaries.getByText('18014398509482619', { exact: true })).toBeVisible()
      })

      await test.step('Open, share, navigate, and edit an expanded record', async () => {
        await page.getByRole('button', { name: /^Fields/ }).click()
        const fields = page.getByRole('region', { name: 'Fields' })
        await fields.getByRole('checkbox', { name: 'Notes' }).click()
        await expect(
          page.getByRole('columnheader', { name: /Field options for Notes/ }),
        ).toHaveCount(0)
        await page.getByRole('button', { name: /^Fields/ }).click()

        const row = page.getByRole('row').filter({ hasText: 'Bulk A' })
        await row.hover()
        await row.getByRole('button', { name: /^Expand record / }).click()
        const drawer = page.getByRole('dialog')
        await expect(drawer.getByRole('heading', { name: 'Bulk A' })).toBeVisible()
        await expect(page).toHaveURL(/[?&]record=[0-9a-f-]{36}/)
        const shareLink = page.url()
        await expect(drawer.getByRole('textbox', { name: 'Notes' })).toBeHidden()
        await drawer.getByText('Hidden fields', { exact: true }).click()
        await expect(drawer.getByRole('textbox', { name: 'Notes' })).toHaveValue('314')

        const name = drawer.getByRole('textbox', { name: 'Name' })
        await name.fill('Bulk A expanded')
        await name.press('Enter')
        await expect(drawer.getByRole('heading', { name: 'Bulk A expanded' })).toBeVisible()
        await expect(page2.getByRole('gridcell', { name: 'Bulk A expanded' })).toBeVisible()
        await drawer.getByRole('button', { name: 'Next record' }).click()
        await expect(page).not.toHaveURL(shareLink)
        await drawer.getByRole('button', { name: 'Previous record' }).click()
        await expect(page).toHaveURL(shareLink)

        await page.reload()
        await expect(drawer.getByRole('heading', { name: 'Bulk A expanded' })).toBeVisible()
        await drawer.getByRole('button', { name: 'Close', exact: true }).click()
        await expect(page).not.toHaveURL(/[?&]record=/)
        const selected = row.getByRole('checkbox', { name: /^Select row / })
        await selected.check()
        await selected.press('Space')
        await expect(drawer.getByRole('heading', { name: 'Bulk A expanded' })).toBeVisible()
        await page.keyboard.press('Escape')
        await expect(drawer).toBeHidden()

        await page.getByRole('button', { name: 'Search records', exact: true }).click()
        await page.getByRole('searchbox', { name: 'Search records' }).fill('Pasted record')
        await expect(row).toHaveCount(0)
        await page.goto(shareLink)
        await expect(drawer.getByRole('heading', { name: 'Bulk A expanded' })).toBeVisible()
        await expect(row).toHaveCount(0)
      })

      await test.step('Undo and redo record changes, retry failed saves, and show presence', async () => {
        await page.keyboard.press('Escape')
        await page.getByRole('button', { name: 'New table', exact: true }).click()
        const tableName = page.getByRole('textbox', { name: 'Table name' })
        await tableName.fill('History')
        await tableName.press('Enter')
        await expect(page.getByRole('grid', { name: 'History' })).toBeVisible()
        await page2.goto(page.url())
        await expect(page.getByRole('img', { name: ADMIN_NAME })).toHaveAttribute(
          'title',
          ADMIN_NAME,
        )

        const paste = (target: ReturnType<Page['locator']>, text: string) =>
          target.evaluate((element, payload) => {
            const data = new DataTransfer()
            data.setData('text/plain', payload)
            element.dispatchEvent(
              new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
            )
          }, text)
        const undo = page.getByRole('button', { name: 'Undo record change' })
        const redo = page.getByRole('button', { name: 'Redo record change' })
        const first = page.locator('[data-grid-cell="0:0"]')
        const second = page.locator('[data-grid-cell="1:0"]')
        const setFirst = async (value: string) => {
          await first.press('Enter')
          const edit = page.getByLabel('Edit cell value')
          await edit.fill(value)
          await edit.press('Enter')
        }

        await paste(page.locator('[data-grid-add-row="true"]'), 'One\nTwo')
        await expect(second).toHaveText('Two')
        await undo.click()
        await expect(first).toHaveCount(0)
        await redo.click()
        await expect(first).toHaveText('One')
        await setFirst('Changed one')
        await expect(undo).toBeEnabled()
        await first.press('Control+z')
        await expect(first).toHaveText('One')
        await first.press('Control+Shift+z')
        await expect(first).toHaveText('Changed one')

        await paste(first, 'Range one\nRange two')
        await expect(second).toHaveText('Range two')
        await undo.click()
        await expect(second).toHaveText('Two')
        await redo.click()
        await expect(second).toHaveText('Range two')

        await page.getByRole('checkbox', { name: 'Select row 1', exact: true }).check()
        await page.getByRole('checkbox', { name: 'Select row 2', exact: true }).check()
        await page.getByRole('button', { name: 'Delete selected' }).click()
        await expect(second).toHaveCount(0)
        await undo.click()
        await expect(second).toHaveText('Range two')
        await redo.click()
        await expect(second).toHaveCount(0)
        await undo.click()
        await expect(first).toHaveText('Range one')

        let reject = true
        await page.route('**/api/v1/tables/*/records', async (route) => {
          if (route.request().method() !== 'PATCH' || !reject) return route.continue()
          await route.fulfill({
            status: 422,
            json: { status: 422, detail: 'Test save rejection.' },
          })
        })
        await setFirst('Retry this edit')
        await expect(first).toHaveAttribute('aria-invalid', 'true')
        await expect(first).toContainText('Retry this edit')
        await expect(page2.locator('[data-grid-cell="0:0"]')).toHaveText('Range one')
        reject = false
        await first.hover()
        await first.getByRole('button', { name: 'Retry' }).click()
        await expect(first).not.toHaveAttribute('aria-invalid', 'true')
        await expect(page2.locator('[data-grid-cell="0:0"]')).toHaveText('Retry this edit')

        reject = true
        await setFirst('Discard this edit')
        await expect(first).toHaveAttribute('aria-invalid', 'true')
        await first.hover()
        await first.getByRole('button', { name: 'Revert' }).click()
        await expect(first).toHaveText('Retry this edit')
        await page.unroute('**/api/v1/tables/*/records')
      })

      await test.step('Manage views and share a link with the grid state', async () => {
        const switcher = page.getByRole('button', { name: /Switch views/ })
        const panel = page.getByRole('complementary', { name: 'Views' })
        const dialog = page.getByRole('dialog')
        await expect(page).toHaveURL(/\/views\/[0-9a-f-]{36}$/)
        const tableId = new URL(page.url()).pathname.split('/')[4]
        const table = await page.request.get(`/api/v1/tables/${tableId}`)
        const fields: { id: string; isPrimary: boolean }[] = (await table.json()).fields
        const primary = fields.find((field) => field.isPrimary)
        if (!primary) throw new Error('Expected the Name field')
        const inserted = await page.request.post(`/api/v1/tables/${tableId}/records`, {
          data: {
            records: Array.from({ length: 60 }, (_, index) => ({
              values: { [primary.id]: `Example ${String(index + 1).padStart(2, '0')}` },
            })),
          },
        })
        expect(inserted.ok()).toBe(true)

        await switcher.click()
        await panel.getByRole('button', { name: 'Create view', exact: true }).click()
        await dialog.getByRole('textbox', { name: 'View name' }).fill('Focused grid')
        await dialog.getByRole('button', { name: 'Create view', exact: true }).click()
        await expect(switcher).toHaveAccessibleName(/Focused grid/)
        await page.getByRole('button', { name: 'Search records', exact: true }).click()
        const search = page.getByRole('searchbox', { name: 'Search records' })
        await search.fill('Example')
        await expect(page.getByRole('gridcell', { name: 'Example 01', exact: true })).toBeVisible()
        await page.getByRole('button', { name: /^Sort/ }).click()
        const sort = page.getByRole('region', { name: 'Sort' })
        await sort.getByLabel('Add a sort field').selectOption({ label: 'Name' })
        await sort.getByLabel('Sort direction').selectOption('desc')
        await expect(page.locator('[data-grid-cell="0:0"]')).toHaveText('Example 60')
        await page.getByRole('button', { name: /^Sort/ }).click()
        await page.getByRole('checkbox', { name: 'Select row 3', exact: true }).check()
        const scroll = page.locator('[data-grid-scroll]')
        await scroll.evaluate((element) => {
          element.scrollTop = 480
        })
        await expect.poll(() => scroll.evaluate((element) => element.scrollTop)).toBe(480)
        await expect(page.getByRole('region', { name: 'Selected record actions' })).toContainText(
          '1 selected',
        )

        await switcher.click()
        await panel.getByRole('button', { name: 'Manage Focused grid', exact: true }).click()
        await panel.getByRole('button', { name: 'Lock configuration' }).click()
        await expect(page.getByRole('button', { name: /^Filters/ })).toBeDisabled()
        await panel.getByRole('button', { name: 'Copy view link' }).click()
        await expect(page.getByText('View link copied', { exact: true })).toBeVisible()
        const link = await page.evaluate(() => navigator.clipboard.readText())
        expect(new URL(link).searchParams.get('selection')).toMatch(/^[0-9a-f-]{36}$/)
        expect(new URL(link).searchParams.get('scroll')).toBe('0:480')
        await page2.goto(link)
        await expect(
          page2.getByRole('button', { name: /Switch views.*Focused grid/ }),
        ).toBeVisible()
        await expect(page2.getByRole('searchbox', { name: 'Search records' })).toHaveValue(
          'Example',
        )
        await expect(page2.getByRole('button', { name: /^Filters/ })).toBeDisabled()
        await expect(page2.getByRole('region', { name: 'Selected record actions' })).toContainText(
          '1 selected',
        )
        await expect
          .poll(() => page2.locator('[data-grid-scroll]').evaluate((element) => element.scrollTop))
          .toBe(480)

        await page.reload()
        await expect(page.getByRole('region', { name: 'Selected record actions' })).toContainText(
          '1 selected',
        )
        await expect.poll(() => scroll.evaluate((element) => element.scrollTop)).toBe(480)
        await switcher.click()
        await panel.getByRole('button', { name: 'Manage Focused grid', exact: true }).click()
        await panel.getByRole('button', { name: 'Duplicate view' }).click()
        await dialog.getByRole('textbox', { name: 'View name' }).fill('Review grid')
        await dialog.getByRole('button', { name: 'Save', exact: true }).click()
        await expect(switcher).toHaveAccessibleName(/Review grid/)
        await expect(page.getByRole('button', { name: /^Filters/ })).toBeEnabled()
        await expect(search).toHaveValue('Example')

        await switcher.click()
        await panel.getByRole('button', { name: 'Manage Review grid', exact: true }).click()
        await panel.getByRole('button', { name: 'Rename view' }).click()
        await dialog.getByRole('textbox', { name: 'View name' }).fill('Renamed grid')
        await dialog.getByRole('button', { name: 'Save', exact: true }).click()
        await expect(switcher).toHaveAccessibleName(/Renamed grid/)
        await panel.getByRole('button', { name: 'Move view up' }).click()
        await expect(panel.locator('button[aria-current="page"]')).toHaveText('Renamed grid')
        await panel.getByRole('button', { name: 'Move view to trash', exact: true }).click()
        await dialog.getByRole('button', { name: 'Move view to trash', exact: true }).click()
        await expect(switcher).toHaveAccessibleName(/Current view Grid/)

        await switcher.click()
        await panel.getByRole('button', { name: 'Create view', exact: true }).click()
        await dialog.getByRole('textbox', { name: 'View name' }).fill('My list')
        await dialog.getByLabel('View type').selectOption('list')
        await dialog.getByRole('checkbox', { name: 'Make this view personal' }).check()
        await dialog.getByRole('button', { name: 'Create view', exact: true }).click()
        await expect(switcher).toHaveAccessibleName(/My list/)
        await switcher.click()
        await expect(panel.getByText('Personal views', { exact: true })).toBeVisible()
        await expect(panel.getByRole('button', { name: 'My list', exact: true })).toHaveAttribute(
          'aria-current',
          'page',
        )
      })

      await test.step('Move Kanban cards between stacks and add a prefilled card', async () => {
        await page.keyboard.press('Escape')
        const tableId = new URL(page.url()).pathname.split('/')[4]
        const tableURL = `/api/v1/tables/${tableId}`
        const response = await page.request.get(tableURL)
        const fields: {
          id: string
          name: string
          options: { options?: { id: string; name: string }[] }
        }[] = (await response.json()).fields
        const name = fields.find((field) => field.name === 'Name')
        const status = fields.find((field) => field.name === 'Status')
        const todo = status?.options.options?.find((option) => option.name === 'To do')
        if (!name || !status || !todo) throw new Error('Expected the Name and Status fields')
        expect(
          (
            await page.request.post(`${tableURL}/records`, {
              data: { records: [{ values: { [name.id]: 'Kanban sample', [status.id]: todo.id } }] },
            })
          ).ok(),
        ).toBe(true)
        expect(
          (
            await page.request.post(`${tableURL}/fields`, {
              data: { name: 'Assignee', type: 'collaborator' },
            })
          ).ok(),
        ).toBe(true)

        const switcher = page.getByRole('button', { name: /Switch views/ })
        await switcher.click()
        await page
          .getByRole('complementary', { name: 'Views' })
          .getByRole('button', { name: 'Create view', exact: true })
          .click()
        const dialog = page.getByRole('dialog')
        await dialog.getByRole('textbox', { name: 'View name' }).fill('Board')
        await dialog.getByLabel('View type').selectOption('kanban')
        await dialog.getByRole('button', { name: 'Create view', exact: true }).click()
        const board = page.getByRole('region', { name: 'Board', exact: true })
        const progress = board.getByRole('region', { name: 'In progress', exact: true })
        await expect(
          board.getByRole('region', { name: 'Uncategorized', exact: true }),
        ).toBeVisible()
        const stackBy = page.getByLabel('Stack cards by')
        await stackBy.selectOption({ label: 'Assignee' })
        await expect(board.getByRole('region', { name: ADMIN_NAME, exact: true })).toBeVisible()
        const saveStack = page.waitForResponse(
          (response) =>
            response.request().method() === 'PATCH' &&
            response.url().includes('/views/') &&
            response.ok() &&
            response.request().postDataJSON().config?.kanban?.stackFieldId === status.id,
        )
        await stackBy.selectOption({ label: 'Status' })
        await saveStack
        await expect(progress).toBeVisible()
        await page.reload()
        await expect(stackBy).toHaveValue(status.id)
        await page2.goto(page.url())

        const card = (parent: ReturnType<Page['getByRole']>) =>
          parent.getByRole('button', { name: 'Kanban sample', exact: true })
        const toDo = board.getByRole('region', { name: 'To do', exact: true })
        const done = board.getByRole('region', { name: 'Done', exact: true })
        await card(toDo).dragTo(done.getByRole('heading', { name: 'Done', exact: true }))
        await expect(card(done)).toBeVisible()
        const otherDone = page2.getByRole('region', { name: 'Done', exact: true })
        await expect(card(otherDone)).toBeVisible()
        await done
          .getByLabel('Move Kanban sample to another stack')
          .selectOption({ label: 'In progress' })
        await expect(card(progress)).toBeVisible()

        await progress.getByRole('button', { name: 'Add card to In progress' }).click()
        await expect(dialog.getByLabel('Status').locator('option:checked')).toHaveText(
          'In progress',
        )
        const title = dialog.getByRole('textbox', { name: 'Name' })
        await title.fill('New card')
        await title.press('Enter')
        await expect(dialog.getByRole('heading', { name: 'New card' })).toBeVisible()
        const otherProgress = page2.getByRole('region', { name: 'In progress', exact: true })
        await expect(
          otherProgress.getByRole('button', { name: 'New card', exact: true }),
        ).toBeVisible()
        await dialog.getByRole('button', { name: 'Close', exact: true }).click()
        await page.getByRole('button', { name: 'Search records', exact: true }).click()
        await page.getByRole('searchbox', { name: 'Search records' }).fill('Kanban sample')
        await expect(progress.getByRole('button', { name: 'New card', exact: true })).toHaveCount(0)
        await expect(card(progress)).toBeVisible()
      })

      await test.step('Browse, reschedule, and add events in the Calendar view', async () => {
        const tableId = new URL(page.url()).pathname.split('/')[4]
        const url = `/api/v1/tables/${tableId}`
        const createDateField = async (name: string, type: 'date' | 'dateTime') => {
          const response = await page.request.post(`${url}/fields`, { data: { name, type } })
          expect(response.ok()).toBe(true)
          return ((await response.json()) as { id: string }).id
        }
        const starts = await createDateField('Starts', 'date')
        const ends = await createDateField('Ends', 'dateTime')
        const table = await page.request.get(url)
        const fields: { id: string; isPrimary: boolean }[] = (await table.json()).fields
        const primary = fields.find((field) => field.isPrimary)
        if (!primary) throw new Error('Expected the Name field')
        const { prefix, end } = await page.evaluate(() => {
          const now = new Date()
          const prefix = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}`
          return { prefix, end: new Date(now.getFullYear(), now.getMonth(), 12, 14).toISOString() }
        })
        const inserted = await page.request.post(`${url}/records`, {
          data: {
            records: [
              {
                values: {
                  [primary.id]: 'Release window',
                  [starts]: `${prefix}-10`,
                  [ends]: end,
                },
              },
            ],
          },
        })
        expect(inserted.ok()).toBe(true)

        const switcher = page.getByRole('button', { name: /Switch views/ })
        await switcher.click()
        await page
          .getByRole('complementary', { name: 'Views' })
          .getByRole('button', { name: 'Create view', exact: true })
          .click()
        const dialog = page.getByRole('dialog')
        await dialog.getByRole('textbox', { name: 'View name' }).fill('Schedule')
        await dialog.getByLabel('View type').selectOption('calendar')
        await dialog.getByRole('button', { name: 'Create view', exact: true }).click()
        await expect(page.getByLabel('Start date field')).toHaveValue(starts)
        await page.getByLabel('End date field').selectOption(ends)
        const day = (number: string, tab = page) =>
          tab.locator(`[data-calendar-day="${prefix}-${number}"]`)
        const event = (number: string, tab = page) =>
          day(number, tab).getByRole('button', { name: /Release window/ })
        await expect(event('10')).toBeVisible()
        await expect(event('12')).toBeVisible()
        await page2.goto(page.url())
        await event('10').dragTo(day('12'), { targetPosition: { x: 8, y: 58 } })
        await expect(event('10')).toHaveCount(0)
        await expect(event('14')).toBeVisible()
        await expect(event('14', page2)).toBeVisible()
        await event('14').click()
        await expect(dialog.getByLabel('Starts', { exact: true })).toHaveValue(`${prefix}-12`)
        await expect(dialog.getByLabel('Ends', { exact: true })).toHaveValue(
          new RegExp(`^${prefix}-14T14:00`),
        )
        await dialog.getByRole('button', { name: 'Close', exact: true }).click()

        await day('16')
          .getByRole('button', { name: /^Add record on/ })
          .click()
        await expect(dialog.getByLabel('Starts', { exact: true })).toHaveValue(`${prefix}-16`)
        const input = dialog.getByRole('textbox', { name: 'Name' })
        await input.fill('Added in calendar')
        await input.press('Enter')
        await expect(dialog.getByRole('heading', { name: 'Added in calendar' })).toBeVisible()
        await dialog.getByRole('button', { name: 'Close', exact: true }).click()
        await expect(
          day('16', page2).getByRole('button', { name: 'Added in calendar' }),
        ).toBeVisible()

        const layout = page.getByLabel('Calendar layout')
        await layout.selectOption('week')
        await expect(page.locator('[data-calendar-layout="week"]')).toHaveCount(7)
        await page.getByRole('button', { name: 'Next period' }).click()
        await expect(page.locator('[data-calendar-layout="week"]')).toHaveCount(7)
        await page.getByRole('button', { name: 'Today', exact: true }).click()
        const saveLayout = page.waitForResponse(
          (response) =>
            response.request().method() === 'PATCH' &&
            response.url().includes('/views/') &&
            response.ok() &&
            response.request().postDataJSON().config?.calendar?.layout === 'agenda',
        )
        await layout.selectOption('agenda')
        await saveLayout
        await expect(event('12')).toBeVisible()
        await expect(day('16').getByRole('button', { name: 'Added in calendar' })).toBeVisible()
        await page.reload()
        await expect(layout).toHaveValue('agenda')
        await expect(event('14')).toBeVisible()
      })

      await test.step('Browse Gallery cards and a grouped List with shared view controls', async () => {
        const tableId = new URL(page.url()).pathname.split('/')[4]
        const url = `/api/v1/tables/${tableId}`
        const table = await page.request.get(url)
        const fields: {
          id: string
          name: string
          options: { options?: { id: string; name: string }[] }
        }[] = (await table.json()).fields
        const name = fields.find((field) => field.name === 'Name')
        const notes = fields.find((field) => field.name === 'Notes')
        const status = fields.find((field) => field.name === 'Status')
        const todo = status?.options.options?.find((option) => option.name === 'To do')
        if (!name || !notes || !status || !todo)
          throw new Error('Expected the Name, Notes, and Status fields')
        expect(
          (
            await page.request.post(`${url}/records`, {
              data: {
                records: [
                  {
                    values: {
                      [name.id]: 'Collection sample',
                      [notes.id]: 'Summary text for the card',
                      [status.id]: todo.id,
                    },
                  },
                ],
              },
            })
          ).ok(),
        ).toBe(true)

        const switcher = page.getByRole('button', { name: /Switch views/ })
        const panel = page.getByRole('complementary', { name: 'Views' })
        const drawer = page.getByRole('dialog')
        await switcher.click()
        await panel.getByRole('button', { name: 'Create view', exact: true }).click()
        await drawer.getByRole('textbox', { name: 'View name' }).fill('Card gallery')
        await drawer.getByLabel('View type').selectOption('gallery')
        await drawer.getByRole('button', { name: 'Create view', exact: true }).click()
        const gallery = page.getByRole('region', { name: 'Card gallery', exact: true })
        await page.getByRole('button', { name: 'Search records', exact: true }).click()
        await page.getByRole('searchbox', { name: 'Search records' }).fill('Collection sample')
        await expect(gallery.getByRole('button', { name: 'Example 01', exact: true })).toHaveCount(
          0,
        )
        await expect(gallery.getByText('Summary text for the card')).toBeVisible()
        await gallery.getByRole('button', { name: 'Collection sample', exact: true }).click()
        await expect(drawer.getByRole('heading', { name: 'Collection sample' })).toBeVisible()
        await drawer.getByRole('button', { name: 'Close', exact: true }).click()

        await page.getByRole('button', { name: /^Fields/ }).click()
        await page
          .getByRole('region', { name: 'Fields', exact: true })
          .getByRole('checkbox', { name: 'Notes' })
          .click()
        await expect(gallery.getByText('Summary text for the card')).toHaveCount(0)
        await page.getByRole('button', { name: /^Fields/ }).click()
        const saved = page.waitForResponse(
          (response) =>
            response.request().method() === 'PATCH' &&
            response.url().includes('/views/') &&
            response.ok() &&
            response.request().postDataJSON().config?.gallery?.fit === 'contain',
        )
        await page.getByLabel('Cover image fit').selectOption('contain')
        await saved
        await page.reload()
        await expect(page.getByLabel('Cover image fit')).toHaveValue('contain')
        await page2.goto(page.url())
        await page.getByRole('button', { name: 'Quick add record' }).click()
        const title = drawer.getByRole('textbox', { name: 'Name' })
        await title.fill('Collection sample added')
        await title.press('Enter')
        await expect(
          page2
            .getByRole('region', { name: 'Card gallery', exact: true })
            .getByRole('button', { name: 'Collection sample added', exact: true }),
        ).toBeVisible()
        await drawer.getByRole('button', { name: 'Close', exact: true }).click()

        await switcher.click()
        await panel.getByRole('button', { name: 'My list', exact: true }).click()
        const list = page.getByRole('region', { name: 'My list', exact: true })
        await page.getByRole('button', { name: /^Group/ }).click()
        await page
          .getByRole('region', { name: 'Group', exact: true })
          .getByLabel('Add a grouping field')
          .selectOption({ label: 'Status' })
        const group = list.getByRole('button', { name: 'Collapse Status group To do', exact: true })
        await expect(group).toBeVisible()
        await page.getByRole('button', { name: /^Group/ }).click()
        await page.setViewportSize({ width: 430, height: 850 })
        await expect(list.getByText('Summary text for the card')).toBeVisible()
        await group.click()
        await expect(
          list.getByRole('button', { name: 'Collection sample', exact: true }),
        ).toHaveCount(0)
        await list.getByRole('button', { name: 'Expand Status group To do', exact: true }).click()
        await list.getByRole('button', { name: 'Collection sample', exact: true }).click()
        await expect(drawer.getByRole('heading', { name: 'Collection sample' })).toBeVisible()
        await drawer.getByRole('button', { name: 'Close', exact: true }).click()
        await page.setViewportSize({ width: 1280, height: 900 })
      })

      await test.step('Paste and drop attachments, preview images, and download originals and ZIPs', async () => {
        const switcher = page.getByRole('button', { name: /Switch views/ })
        const panel = page.getByRole('complementary', { name: 'Views' })
        await switcher.click()
        await panel.getByRole('button', { name: 'Grid', exact: true }).click()
        await page.getByRole('button', { name: 'Add field', exact: true }).first().click()
        const dialog = page.getByRole('dialog')
        await dialog.getByLabel('Field name').fill('Files')
        await dialog.getByRole('button', { name: 'Attachment', exact: true }).click()
        await dialog.getByRole('button', { name: 'Create', exact: true }).click()
        await expect(dialog).toBeHidden()
        await page.getByRole('button', { name: 'Search records', exact: true }).click()
        await page.getByRole('searchbox', { name: 'Search records' }).fill('Collection sample')
        const row = page
          .getByRole('row')
          .filter({ has: page.getByRole('gridcell', { name: 'Collection sample', exact: true }) })
        await expect(row).toBeVisible()
        await page.locator('[data-grid-scroll]').evaluate((node) => {
          node.scrollLeft = node.scrollWidth
        })
        const heading = page.getByRole('columnheader', { name: /Field options for Files/ })
        await expect(heading).toBeAttached()
        const index = await heading.getAttribute('aria-colindex')
        const cell = row.locator(`td[aria-colindex="${index}"]`)
        await cell.evaluate(async (element) => {
          const canvas = document.createElement('canvas')
          canvas.width = 360
          canvas.height = 180
          canvas.getContext('2d')?.fillRect(20, 20, 180, 90)
          const photo = await new Promise<Blob | null>((resolve) =>
            canvas.toBlob(resolve, 'image/png'),
          )
          if (!photo) throw new Error('Failed to generate the image fixture')
          const data = new DataTransfer()
          data.items.add(new File([photo], 'sample.png', { type: 'image/png' }))
          element.dispatchEvent(
            new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
          )
        })
        await expect(cell.getByRole('img', { name: 'sample.png' })).toBeVisible()
        await cell.getByRole('button', { name: 'Manage attachments' }).click()
        const drawer = page.getByRole('dialog', { name: 'Collection sample' })
        const files = drawer.getByRole('region', { name: 'Files', exact: true })
        await expect(files.getByText('sample.png', { exact: true })).toBeVisible()
        await page2.goto(page.url())
        await files.evaluate((element) => {
          const data = new DataTransfer()
          data.items.add(new File(['A short note.'], 'note.txt', { type: 'text/plain' }))
          element.dispatchEvent(
            new DragEvent('drop', { dataTransfer: data, bubbles: true, cancelable: true }),
          )
        })
        // Within the Files region: the record's history may list the file too.
        await expect(
          page2
            .getByRole('dialog', { name: 'Collection sample' })
            .getByRole('region', { name: 'Files', exact: true })
            .getByText('note.txt', { exact: true }),
        ).toBeVisible()
        await files.getByRole('button', { name: 'Preview sample.png' }).click()
        const preview = page.getByRole('dialog', { name: 'sample.png', exact: true })
        await expect
          .poll(() =>
            preview
              .getByRole('img', { name: 'sample.png' })
              .evaluate((img: HTMLImageElement) => img.naturalWidth),
          )
          .toBe(360)
        await preview.getByRole('button', { name: 'Close', exact: true }).click()

        let downloaded = page.waitForEvent('download')
        await files.getByRole('button', { name: 'Download sample.png' }).click()
        expect((await downloaded).suggestedFilename()).toBe('sample.png')
        downloaded = page.waitForEvent('download')
        await files.getByRole('button', { name: 'Download ZIP' }).click()
        expect((await downloaded).suggestedFilename()).toBe('attachments.zip')
        await files.getByRole('button', { name: 'Remove note.txt' }).click()
        await expect(files.getByText('note.txt', { exact: true })).toHaveCount(0)
        await drawer.getByRole('button', { name: 'Close', exact: true }).click()

        await switcher.click()
        await panel.getByRole('button', { name: 'Card gallery', exact: true }).click()
        await page.getByLabel('Cover attachment field').selectOption({ label: 'Files' })
        await expect(
          page
            .getByRole('region', { name: 'Card gallery' })
            .getByRole('img', { name: 'sample.png' }),
        ).toBeVisible()
      })

      await test.step('Customize a form, submit a record with a file, and see the live grid update', async () => {
        const switcher = page.getByRole('button', { name: /Switch views/ })
        const panel = page.getByRole('complementary', { name: 'Views' })
        const dialog = page.getByRole('dialog')
        const tablePath = new URL(page.url()).pathname.split('/views/')[0]
        if (!tablePath) throw new Error('Expected the table URL')
        await page2.goto(tablePath)
        await expect(page2.getByRole('grid', { name: 'History' })).toBeVisible()
        await switcher.click()
        await panel.getByRole('button', { name: 'Create view', exact: true }).click()
        await dialog.getByRole('textbox', { name: 'View name' }).fill('Intake')
        await dialog.getByLabel('View type').selectOption('form')
        await dialog.getByRole('button', { name: 'Create view', exact: true }).click()
        const form = page.getByRole('region', { name: 'Intake', exact: true })
        await form.getByRole('button', { name: 'Configure form' }).click()
        const name = form.getByRole('group', { name: 'Name', exact: true })
        await name.getByRole('textbox', { name: 'Field label' }).fill('Project name')
        await name
          .getByRole('textbox', { name: 'Help text' })
          .fill('Give the project a short title.')
        await name.getByRole('checkbox', { name: 'Required' }).check()
        await form
          .getByRole('group', { name: 'Notes', exact: true })
          .getByRole('checkbox', { name: 'Shown on the form' })
          .uncheck()
        // A hidden field keeps its place in the order, so Status first moves
        // past the hidden Notes and then past Name.
        await form.getByRole('button', { name: 'Move Status up' }).click()
        await form.getByRole('button', { name: 'Move Status up' }).click()
        await form.getByRole('button', { name: 'Save', exact: true }).click()
        await expect(form.getByRole('textbox', { name: 'Project name' })).toBeVisible()
        await page.reload()
        await expect(form.locator('form label').first()).toHaveText('Status')
        await expect(form.getByRole('textbox', { name: 'Notes' })).toHaveCount(0)
        await expect(form.getByText('Give the project a short title.')).toBeVisible()
        const project = form.getByRole('textbox', { name: 'Project name' })
        await form.getByRole('button', { name: 'Submit record' }).click()
        expect(
          await project.evaluate((input: HTMLInputElement) => input.validity.valueMissing),
        ).toBe(true)
        await project.fill('Collection sample from form')
        await form.getByLabel('Status', { exact: true }).selectOption({ label: 'In progress' })
        await form.getByLabel('Files', { exact: true }).setInputFiles({
          name: 'submission.txt',
          mimeType: 'text/plain',
          buffer: Buffer.from('Files submitted with the form.'),
        })
        await form.getByRole('button', { name: 'Submit record' }).click()
        await expect(form.getByText('Record submitted', { exact: true })).toBeVisible()
        await expect(
          page2.getByRole('gridcell', { name: 'Collection sample from form', exact: true }),
        ).toBeVisible()
        await form.getByRole('button', { name: 'Submit another' }).click()
        await expect(project).toHaveValue('')
      })

      await test.step('Import German-locale CSV rows and export the current view to CSV and JSON', async () => {
        const tablePath = new URL(page.url()).pathname.split('/views/')[0]
        if (!tablePath) throw new Error('Expected the table URL')
        await page.goto(tablePath)
        const grid = page.getByRole('grid', { name: 'History' })
        await expect(grid).toBeVisible()
        const columnCount = Number(await grid.getAttribute('aria-colcount'))

        // Import German/European semicolon CSV via Paste tab, creating a numeric + date column.
        await page.getByRole('button', { name: 'More toolbar actions' }).click()
        await page.getByRole('menuitem', { name: 'Import', exact: true }).click()
        const dialog = page.getByRole('dialog')
        await dialog.getByRole('tab', { name: 'Paste rows' }).click()
        await dialog
          .getByRole('textbox')
          .fill(
            'Name;Budget;DueDate\nCollection sample Europa;12345678901234567890,12;02.12.2026\n',
          )
        await dialog.getByRole('button', { name: 'Preview mapping' }).click()
        await expect(dialog.getByText(/1 rows · DE/)).toBeVisible()
        await dialog.getByRole('button', { name: 'Import records' }).click()
        await expect(dialog).toBeHidden()

        // Imported record appears live on both tabs.
        await expect(
          page2.getByRole('gridcell', { name: 'Collection sample Europa', exact: true }),
        ).toBeVisible()

        // The export names the fields the grid shows, so wait for the grid to
        // show the two fields the import created before exporting.
        await expect(grid).toHaveAttribute('aria-colcount', String(columnCount + 2))

        // Export current view to German Excel CSV and verify BOM, ';', ',', and DD.MM.YYYY.
        await page.getByRole('button', { name: 'More toolbar actions' }).click()
        await page.getByRole('menuitem', { name: 'Export', exact: true }).click()
        const exportDialog = page.getByRole('dialog')
        await exportDialog.getByLabel('Locale').selectOption('de')
        const [csvDownload] = await Promise.all([
          page.waitForEvent('download'),
          exportDialog.getByRole('button', { name: 'Export', exact: true }).click(),
        ])
        expect(csvDownload.suggestedFilename()).toMatch(/\.csv$/i)
        const csvStream = await csvDownload.createReadStream()
        const chunks: Buffer[] = []
        for await (const chunk of csvStream) chunks.push(Buffer.from(chunk))
        const rawBytes = Buffer.concat(chunks)
        expect(rawBytes.subarray(0, 3).equals(Buffer.from([0xef, 0xbb, 0xbf]))).toBe(true)
        const csvText = rawBytes.subarray(3).toString('utf8')
        expect(csvText).toContain('Collection sample Europa')
        expect(csvText).toContain('12345678901234567890,12')
        expect(csvText).toContain('02.12.2026')
      })

      await test.step('Search the base from the command palette and open a record where it lives', async () => {
        // The page is on the History table; the record is in the first one.
        await page.keyboard.press('ControlOrMeta+k')
        const palette = page.getByRole('dialog', { name: 'Command palette' })
        const input = palette.getByRole('searchbox', { name: 'Command palette' })
        await input.fill('Bulk A expanded')
        await expect(palette.getByText('In this base')).toBeVisible()
        await expect(palette.getByRole('button', { name: /^Bulk A expanded Record/ })).toBeVisible()
        await input.press('Enter')
        await expect(palette).toBeHidden()
        const drawer = page.getByRole('dialog')
        await expect(drawer.getByRole('heading', { name: 'Bulk A expanded' })).toBeVisible()
        await expect(page).toHaveURL(/[?&]record=[0-9a-f-]{36}/)
        await drawer.getByRole('button', { name: 'Close', exact: true }).click()
        await expect(page.getByRole('grid', { name: 'Table 1' })).toBeVisible()

        // Nothing in the base matches: the palette says so and stays put.
        await page.keyboard.press('ControlOrMeta+k')
        await input.fill('no-such-thing-anywhere')
        await expect(palette.getByText('Nothing in this base matches.')).toBeVisible()
        await expect(palette.getByRole('button', { name: 'Show more results' })).toHaveCount(0)
        await page.keyboard.press('Escape')
        await expect(palette).toBeHidden()
      })

      await test.step('Manage several tables from the base overview, with deep links that name the table', async () => {
        // The chip with the base's name leads to the overview of the base.
        const basePath = new URL(page.url()).pathname.split('/tables/')[0]
        if (!basePath) throw new Error('Expected the base URL')
        await page.goto(basePath)
        await expect(page).toHaveURL(/\/bases\/[0-9a-f-]{36}$/)
        await expect(
          page.getByRole('heading', { name: 'M0 Smoke Base', exact: true }),
        ).toBeVisible()
        const openLinks = page.getByRole('link', { name: /^Open / })
        await expect(openLinks).toHaveText(['Table 1', 'History'])
        const baseChip = page.getByRole('link', { name: 'M0 Smoke Base', exact: true })

        // A view of the second table opens that table, not the first, and the
        // address keeps doing so after a reload.
        const historyCard = page.getByRole('listitem').filter({
          has: page.getByRole('link', { name: 'Open History', exact: true }),
        })
        await historyCard.getByRole('link', { name: 'Grid', exact: true }).click()
        await expect(page).toHaveURL(/\/tables\/[0-9a-f-]{36}\/views\/[0-9a-f-]{36}$/)
        expect(page.url()).not.toContain(firstTableId)
        await expect(page.getByRole('grid', { name: 'History', exact: true })).toBeVisible()
        const historyURL = page.url()
        await page.reload()
        await expect(page.getByRole('grid', { name: 'History', exact: true })).toBeVisible()
        await expect(page).toHaveURL(historyURL)

        // A deep link to the first table opens it from the second table's page.
        await page.goto(firstTableURL)
        await expect(page.getByRole('grid', { name: 'Table 1', exact: true })).toBeVisible()

        // Back in the overview: move a table, rename one, and copy one.
        await baseChip.click()
        await expect(openLinks).toHaveText(['Table 1', 'History'])
        await page.getByRole('button', { name: 'Actions for Table 1' }).click()
        await page.getByRole('menuitem', { name: 'Move table up' }).click()
        await expect(openLinks).toHaveText(['History', 'Table 1'])

        const dialog = page.getByRole('dialog')
        await page.getByRole('button', { name: 'Actions for History' }).click()
        await page.getByRole('menuitem', { name: 'Rename table' }).click()
        await expect(dialog).toBeVisible()
        await dialog.getByLabel('Table name').fill('Archive')
        await dialog.getByRole('button', { name: 'Save' }).click()
        await expect(dialog).toBeHidden()
        await expect(openLinks).toHaveText(['Archive', 'Table 1'])

        await page.getByRole('button', { name: 'Actions for Table 1' }).click()
        await page.getByRole('menuitem', { name: 'Duplicate table' }).click()
        await expect(dialog).toBeVisible()
        await expect(dialog.getByLabel('Structure only')).toBeChecked()
        await expect(dialog.getByLabel('Table name')).toHaveValue('Table 1 copy')
        await dialog.getByRole('button', { name: 'Create' }).click()
        await expect(dialog).toBeHidden()
        // The copy opens at once; it has the fields and views, and no records.
        await expect(page).toHaveURL(/\/tables\/[0-9a-f-]{36}\/views\/[0-9a-f-]{36}$/)
        await expect(page.getByRole('grid', { name: 'Table 1 copy', exact: true })).toBeVisible()
        await expect(page.locator('[data-grid-cell="0:0"]')).toHaveCount(0)

        // The actions of the open table trash it, after a confirmation, and the
        // page moves on to another table.
        await page.getByRole('button', { name: 'Actions for Table 1 copy' }).click()
        await page.getByRole('menuitem', { name: 'Move table to trash' }).click()
        await dialog.getByRole('button', { name: 'Move table to trash' }).click()
        await expect(dialog).toBeHidden()
        await expect(page.getByRole('grid', { name: 'Table 1 copy', exact: true })).toHaveCount(0)
        await expect(page.getByRole('grid')).toBeVisible()
        await expect(page.getByRole('navigation')).not.toContainText('Table 1 copy')

        // The overview lists what is in the trash of the base, and brings it back.
        await baseChip.click()
        const trash = page.getByRole('region', { name: 'Trash of this base' })
        await expect(trash).toBeVisible()
        const trashed = trash.getByRole('listitem').filter({ hasText: 'Table 1 copy' })
        await expect(trashed).toHaveCount(1)
        await expect(openLinks).toHaveText(['Archive', 'Table 1'])
        await trashed.getByRole('button', { name: 'Restore' }).click()
        await expect(trashed).toHaveCount(0)
        await expect(openLinks).toHaveText(['Archive', 'Table 1', 'Table 1 copy'])
        await openLinks.nth(2).click()
        await expect(page.getByRole('grid', { name: 'Table 1 copy', exact: true })).toBeVisible()
        await expect(page).toHaveURL(/\/tables\/[0-9a-f-]{36}\/views\/[0-9a-f-]{36}$/)
      })

      let automationBase = ''
      await test.step('Search, create, and unlink records with a live chained lookup', async () => {
        const baseId = new URL(page.url()).pathname.split('/')[2]
        if (!baseId) throw new Error('Expected the base URL')
        automationBase = baseId
        await verifyLinkedCalculations(page, page2, baseId)
      })

      await test.step('Submit public forms and verify share-link passwords, framing, and revocation', async () => {
        const tableId = new URL(page.url()).pathname.split('/')[4]
        if (!tableId) throw new Error('Expected an open table')
        await verifyPublicSharing(page, browser, tableId, {
          email: ADMIN_EMAIL,
          password: ADMIN_PASSWORD,
        })
      })

      await test.step('Build, test and run an automation in the visual builder', async () => {
        await verifyAutomations(page, automationBase)
      })

      // Verify /metrics responds on dev server as well.
      const metricsRes = await page.request.get('/metrics')
      expect(metricsRes.status()).toBe(200)
      const metricsText = await metricsRes.text()
      expect(metricsText).toContain('deskdb_http_requests_total')
      expect(metricsText).toContain('deskdb_db_pool_max_conns')
      expect(metricsText).toContain('deskdb_realtime_connections')

      expect(errors, `Unexpected console/page errors on tab 1:\n${errors.join('\n')}`).toEqual([])
      expect(errors2, `Unexpected console/page errors on tab 2:\n${errors2.join('\n')}`).toEqual([])
      expect(
        cspViolations,
        `Content-Security-Policy violations in the core flows:\n${cspViolations.join('\n')}`,
      ).toEqual([])

      await context.close()

      await test.step('Register a passkey and sign in with it, alone and as a second factor', async () => {
        await verifyPasskeys(browser, { email: ADMIN_EMAIL, password: ADMIN_PASSWORD })
      })
    })
  })
