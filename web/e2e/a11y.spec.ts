import AxeBuilder from '@axe-core/playwright'
import { type BrowserContext, expect, type Page, test } from '@playwright/test'
import { accountMenu, workspaceMenu } from './shell-menu'
import { createTeamBase, type TeamBase } from './team-flow'
import { awayFromStepEdge, totpCode } from './totp'

// Accessibility checks of issue #87. Every core flow is scanned with axe-core
// against WCAG 2.0/2.1/2.2 A and AA; a serious or critical violation fails the
// run. The checks run after the smoke flow (see the a11y project in
// playwright.config.ts), which performs the first-run setup, and sign in as the
// administrator it created.
const ADMIN = { email: 'ada@example.org', password: 'correct horse battery staple' }

const WCAG_TAGS = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']

/** Fails when axe finds a serious or critical violation on the page as it is now. */
async function expectAccessible(page: Page, label: string, options: { include?: string } = {}) {
  let builder = new AxeBuilder({ page }).withTags(WCAG_TAGS)
  if (options.include) builder = builder.include(options.include)
  const results = await builder.analyze()
  // A scan that checked nothing would pass vacuously.
  expect(results.passes.length, `${label}: axe ran no checks`).toBeGreaterThan(5)
  if (process.env.A11Y_VERBOSE) {
    for (const v of results.violations)
      console.log(`${label}: ${v.id} ${v.impact} x${v.nodes.length}`)
  }
  const serious = results.violations.filter(
    (violation) => violation.impact === 'serious' || violation.impact === 'critical',
  )
  const report = serious.map(
    (violation) =>
      `${violation.id} (${violation.impact}): ${violation.help}\n` +
      violation.nodes
        .slice(0, 4)
        .map(
          (node) =>
            `    ${node.target.join(' ')}\n    ${node.failureSummary?.split('\n')[1] ?? ''}`,
        )
        .join('\n'),
  )
  expect(report, `${label}: axe found serious or critical violations`).toEqual([])
}

async function signIn(page: Page) {
  await page.goto('/sign-in')
  await page.getByLabel('Email address').fill(ADMIN.email)
  await page.getByLabel('Password').fill(ADMIN.password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Bases' })).toBeVisible()
}

async function closeDialog(page: Page) {
  await page.getByRole('dialog').getByRole('button', { name: 'Close', exact: true }).click()
  await expect(page.getByRole('dialog')).toBeHidden()
}

test.describe
  .serial('Accessibility (WCAG 2.2 AA) core flows', () => {
    test.describe.configure({ retries: 0 })

    let context: BrowserContext
    let page: Page
    let base: TeamBase

    test.beforeAll(async ({ browser }) => {
      context = await browser.newContext({ locale: 'en-US' })
      page = await context.newPage()
      await signIn(page)
      base = await createTeamBase(page, 'Accessibility base')
    })

    test.afterAll(async () => {
      await context.close()
    })

    test('sign in page', async ({ browser }) => {
      const anonymous = await browser.newContext({ locale: 'en-US' })
      try {
        const visitor = await anonymous.newPage()
        await visitor.goto('/sign-in')
        await expect(visitor.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible()
        await expectAccessible(visitor, 'sign-in')
        // A wrong password is announced and linked to the form.
        await visitor.getByLabel('Email address').fill(ADMIN.email)
        await visitor.getByLabel('Password').fill('wrong password here')
        await visitor.getByRole('button', { name: 'Sign in', exact: true }).click()
        await expect(visitor.getByRole('alert')).toBeVisible()
        // The error is announced (role alert) and linked to the fields it is about.
        await expect(visitor.getByLabel('Password')).toHaveAttribute('aria-invalid', 'true')
        await expect(visitor.getByLabel('Password')).toHaveAccessibleDescription(/.+/)
        await expectAccessible(visitor, 'sign-in with an error')
      } finally {
        await anonymous.close()
      }
    })

    test('bases and create base dialog', async () => {
      await page.goto('/')
      await expect(page.getByRole('heading', { name: 'Bases' })).toBeVisible()
      await expectAccessible(page, 'bases')
      await page.getByRole('button', { name: 'New base' }).first().click()
      await expect(page.getByRole('dialog')).toBeVisible()
      await expectAccessible(page, 'create base dialog')
      await closeDialog(page)
      await page.goto(`/bases/${base.baseId}`)
      await expect(page.getByRole('link', { name: /^Open / }).first()).toBeVisible()
      await expectAccessible(page, 'base overview')
    })

    test('grid, editing, record drawer, filters and sorts', async () => {
      await page.goto(`/bases/${base.baseId}/tables/${base.tableId}/views/${base.viewId}`)
      const grid = page.getByRole('grid')
      await expect(grid).toBeVisible()
      await expectAccessible(page, 'grid')

      // The grid follows the ARIA grid pattern: counts, indexes and one tab stop.
      await expect(grid).toHaveAttribute('aria-rowcount', /\d+/)
      await expect(grid).toHaveAttribute('aria-colcount', /\d+/)
      await expect(grid.getByRole('row').nth(1)).toHaveAttribute('aria-rowindex', '2')
      await expect(page.locator('[data-grid-cell][tabindex="0"]')).toHaveCount(1)

      // Edit in the grid: F2 opens the editor, Enter commits and announces.
      const cell = page.locator('[data-grid-cell="0:0"]')
      await cell.focus()
      await page.keyboard.press('F2')
      await page.keyboard.type(' edited')
      await page.keyboard.press('Enter')
      await expect(cell).toContainText('edited')
      await expect(page.getByRole('status').filter({ hasText: /updated to/ })).toHaveCount(1)
      await expectAccessible(page, 'grid after an edit')

      // The shortcut help opens with F1 and is a labelled dialog.
      await page.locator('[data-grid-cell="0:0"]').focus()
      await page.keyboard.press('F1')
      await expect(page.getByRole('dialog', { name: 'Keyboard shortcuts' })).toBeVisible()
      await expectAccessible(page, 'keyboard help')
      await page.keyboard.press('Escape')
      await expect(page.getByRole('dialog')).toBeHidden()
      // Focus returns to the cell that had it.
      await expect(page.locator('[data-grid-cell="0:0"]')).toBeFocused()

      // Record drawer.
      await page.getByRole('button', { name: /^Expand record 1/ }).click()
      await expect(page.getByRole('dialog')).toBeVisible()
      await expectAccessible(page, 'record drawer')
      await closeDialog(page)

      // Filters and sorts.
      await page.getByRole('button', { name: /^Filters/ }).click()
      const filters = page.getByRole('region', { name: 'Filters' })
      await expectAccessible(page, 'filters')
      await filters.getByRole('button', { name: 'Remove condition' }).click()
      await page.getByRole('button', { name: /^Filters/ }).click()
      await page.getByRole('button', { name: /^Sort/ }).click()
      await expectAccessible(page, 'sorts')
    })

    test('grid keyboard alternatives to dragging and target sizes', async () => {
      // Two more records so a selection spans several rows.
      const detail = (await (await page.request.get(`/api/v1/tables/${base.tableId}`)).json()) as {
        fields: { id: string; isPrimary: boolean }[]
      }
      const primary = detail.fields.find((field) => field.isPrimary)?.id ?? ''
      await page.request.post(`/api/v1/tables/${base.tableId}/records`, {
        data: {
          records: [{ values: { [primary]: 'Fill me' } }, { values: { [primary]: 'Fill me too' } }],
        },
      })
      await page.goto(`/bases/${base.baseId}/tables/${base.tableId}/views/${base.viewId}`)
      await expect(page.getByRole('grid')).toBeVisible()
      await expect(page.locator('[data-grid-cell="2:0"]')).toBeVisible()

      // Fill down with Ctrl+D (2.5.7: the fill handle needs a drag).
      const first = page.locator('[data-grid-cell="0:0"]')
      const firstText = ((await first.textContent()) ?? '').trim()
      await first.focus()
      await page.keyboard.press('Shift+ArrowDown')
      await expect(page.locator('[data-grid-cell="1:0"]')).toBeFocused()
      await page.keyboard.press('Shift+ArrowDown')
      await expect(page.locator('[data-grid-cell="2:0"]')).toBeFocused()
      await page.keyboard.press('Control+d')
      await expect(page.locator('[data-grid-cell="2:0"]')).toHaveText(firstText)
      await expect(page.getByRole('status').filter({ hasText: /cells filled/ })).toHaveCount(1)

      // Move a column with Alt+Shift+Arrow (2.5.7: reordering needs a drag).
      const headers = page
        .getByRole('columnheader')
        .filter({ has: page.locator('[data-column-menu]') })
      const before = await headers.allInnerTexts()
      expect(before.length).toBeGreaterThan(1)
      await first.focus()
      await page.keyboard.press('Alt+Shift+ArrowRight')
      await expect
        .poll(async () => (await headers.allInnerTexts())[1], { timeout: 10_000 })
        .toBe(before[0])
      await expect(page.getByRole('status').filter({ hasText: /moved to position 2/ })).toHaveCount(
        1,
      )
      // ... and back, so the view is as it was.
      await page.locator('[data-grid-cell="0:1"]').focus()
      await page.keyboard.press('Alt+Shift+ArrowLeft')
      await expect.poll(async () => (await headers.allInnerTexts())[0]).toBe(before[0])

      // The single-pointer alternative: the column menu moves it too.
      await page
        .getByRole('button', { name: /^Field options for / })
        .first()
        .click()
      await expect(page.getByRole('menuitem', { name: 'Move right' })).toBeVisible()
      await page.keyboard.press('Escape')

      // Targets are at least 24 by 24 CSS pixels (2.5.8).
      const small = await page
        .locator('[data-grid-scroll] button, [data-grid-scroll] input[type="checkbox"]')
        .evaluateAll((elements) =>
          elements
            .map((element) => ({
              rect: element.getBoundingClientRect(),
              label: element.outerHTML.slice(0, 80),
            }))
            .filter(({ rect }) => rect.width > 0 && (rect.width < 24 || rect.height < 24))
            .map(({ label }) => label),
        )
      expect(small, 'interactive targets smaller than 24 by 24 pixels').toEqual([])

      // The focused cell is never covered by the sticky header (2.4.11).
      await page.locator('[data-grid-cell="2:0"]').focus()
      for (let i = 0; i < 2; i += 1) await page.keyboard.press('ArrowUp')
      const covered = await page.evaluate(() => {
        const cell = document.activeElement?.getBoundingClientRect()
        const header = document.querySelector('[data-grid-scroll] thead')?.getBoundingClientRect()
        return Boolean(cell && header && cell.top < header.bottom - 1 && cell.bottom > header.top)
      })
      expect(covered, 'the focused cell lies under the sticky header').toBe(false)
    })

    test('menus work with the keyboard', async () => {
      await page.goto(`/bases/${base.baseId}/tables/${base.tableId}/views/${base.viewId}`)
      await expect(page.getByRole('grid')).toBeVisible()
      const trigger = page.getByRole('button', { name: 'More toolbar actions' })
      const menu = page.getByRole('menu')
      const items = menu.locator('[role^="menuitem"]:not([disabled])')
      await trigger.focus()
      await page.keyboard.press('Enter')
      await expect(items.first()).toBeFocused()
      await page.keyboard.press('ArrowDown')
      await expect(items.nth(1)).toBeFocused()
      await page.keyboard.press('End')
      await expect(items.last()).toBeFocused()
      await page.keyboard.press('Home')
      await expect(items.first()).toBeFocused()
      await page.keyboard.press('Escape')
      await expect(menu).toBeHidden()
      await expect(trigger).toBeFocused()
      await page.keyboard.press('ArrowUp')
      await expect(items.last()).toBeFocused()
      // The button itself answers too, when the focus is back on it.
      await trigger.focus()
      await page.keyboard.press('ArrowDown')
      await expect(items.first()).toBeFocused()
      await trigger.focus()
      await page.keyboard.press('Escape')
      await expect(menu).toBeHidden()
      await page.keyboard.press('Enter')
      await page.keyboard.press('Tab')
      await expect(menu).toBeHidden()
      await expect(trigger).not.toBeFocused()
    })

    test('the tables of a base can be reached at 768 pixels', async () => {
      const size = page.viewportSize()
      await page.setViewportSize({ width: 768, height: 800 })
      try {
        await page.goto(`/bases/${base.baseId}/tables/${base.tableId}/views/${base.viewId}`)
        const picker = page.getByRole('button', { name: /^Tables of this base/ })
        await expect(picker).toBeInViewport({ ratio: 1 })
        await picker.focus()
        await page.keyboard.press('Enter')
        await expect(page.getByRole('menuitemradio').first()).toBeFocused()
        await page.keyboard.press('Escape')
      } finally {
        if (size) await page.setViewportSize(size)
      }
    })

    test('screen reader mode', async () => {
      await page.goto(`/bases/${base.baseId}/tables/${base.tableId}/views/${base.viewId}`)
      await expect(page.getByRole('grid')).toBeVisible()
      await page.getByRole('button', { name: 'More toolbar actions' }).click()
      await page.getByRole('menuitemcheckbox', { name: 'Screen reader mode', exact: true }).click()
      const table = page.locator('[data-grid-screen-reader] table')
      await expect(table).toBeVisible()
      await expect(table.getByRole('columnheader').first()).toBeVisible()
      await expect(table.getByRole('rowheader').first()).toContainText('edited')
      await expect(page.getByRole('navigation', { name: 'Pages' })).toBeVisible()
      await expectAccessible(page, 'screen reader mode')
      // A record created elsewhere is announced in the live region.
      const response = await page.request.get(`/api/v1/tables/${base.tableId}`)
      const detail = (await response.json()) as { fields: { id: string; isPrimary: boolean }[] }
      const primary = detail.fields.find((field) => field.isPrimary)?.id ?? ''
      await page.request.post(`/api/v1/tables/${base.tableId}/records`, {
        data: { records: [{ values: { [primary]: 'Announced record' } }] },
      })
      await expect(
        page.getByRole('status').filter({ hasText: /Records changed: 1 added/ }),
      ).toHaveCount(1)
      await page.getByRole('button', { name: 'More toolbar actions' }).click()
      await page.getByRole('menuitemcheckbox', { name: 'Screen reader mode', exact: true }).click()
      await expect(page.getByRole('grid')).toBeVisible()
    })

    test('comments, notifications, sharing, members and permissions', async () => {
      await page.goto(base.recordUrl)
      const drawer = page.getByRole('dialog')
      await expect(drawer).toBeVisible()
      await expectAccessible(page, 'record drawer with comments')
      await closeDialog(page)

      await page.getByRole('button', { name: /^Notifications/ }).click()
      await expect(page.getByRole('dialog', { name: 'Notifications' })).toBeVisible()
      await expectAccessible(page, 'notifications')
      await closeDialog(page)

      await workspaceMenu(page, 'Members')
      await expect(page.getByRole('dialog', { name: 'Members' })).toBeVisible()
      await expectAccessible(page, 'members')
      await closeDialog(page)
    })

    test('create table, views panel and permissions', async () => {
      await page.goto(`/bases/${base.baseId}`)
      await page.getByRole('button', { name: 'New table', exact: true }).first().click()
      const dialog = page.getByRole('dialog')
      await expect(dialog).toBeVisible()
      await expectAccessible(page, 'create table dialog')
      await dialog.getByRole('textbox').first().fill('Accessible table')
      await dialog
        .getByRole('button', { name: /^Create/ })
        .last()
        .click()
      await expect(page.getByRole('dialog')).toBeHidden()

      await page.goto(`/bases/${base.baseId}/tables/${base.tableId}/views/${base.viewId}`)
      await expect(page.getByRole('grid')).toBeVisible()
      await page.getByRole('button', { name: /Switch views/ }).click()
      await expect(page.getByRole('complementary', { name: 'Views' })).toBeVisible()
      // The panel is a popup over the grid; it is scanned on its own.
      await expectAccessible(page, 'views panel with sharing actions', {
        include: 'aside',
      })
      await page.keyboard.press('Escape')

      await page.getByRole('button', { name: 'Permissions', exact: true }).click()
      await expect(page.getByRole('dialog')).toBeVisible()
      await expectAccessible(page, 'permissions')
      await closeDialog(page)
    })

    test('forms: build and fill', async () => {
      await page.goto(`/bases/${base.baseId}/tables/${base.tableId}/views/${base.viewId}`)
      await expect(page.getByRole('grid')).toBeVisible()
      await page.getByRole('button', { name: /Switch views/ }).click()
      await page
        .getByRole('complementary', { name: 'Views' })
        .getByRole('button', { name: 'Create view', exact: true })
        .click()
      const dialog = page.getByRole('dialog')
      await dialog.getByRole('textbox', { name: 'View name' }).fill('Intake')
      await dialog.getByLabel('View type').selectOption('form')
      await expectAccessible(page, 'create view dialog')
      await dialog.getByRole('button', { name: 'Create view', exact: true }).click()
      const form = page.getByRole('region', { name: 'Intake', exact: true })
      await expect(form).toBeVisible()
      await expectAccessible(page, 'form, as filled in')
      await form.getByRole('button', { name: 'Configure form' }).click()
      await expect(form.getByRole('button', { name: 'Save', exact: true })).toBeVisible()
      await expectAccessible(page, 'form builder')
      await form.getByRole('button', { name: 'Save', exact: true }).click()
      const input = form.getByRole('textbox').first()
      await input.fill('Accessible submission')
      await form.getByRole('button', { name: 'Submit record' }).click()
      await expect(form.getByText('Record submitted', { exact: true })).toBeVisible()
      await expectAccessible(page, 'form after a submission')
    })

    test('admin panel', async () => {
      await page.goto('/admin')
      await expect(page.getByRole('heading', { level: 1 }).first()).toBeVisible()
      await expectAccessible(page, 'admin panel')
      // M5-S11: the sign-in security section.
      await page.goto('/admin/security')
      await expect(page.getByRole('heading', { name: 'Sign-in security' })).toBeVisible()
      await expectAccessible(page, 'admin sign-in security')
    })

    test('dark theme', async () => {
      await page.emulateMedia({ colorScheme: 'dark' })
      try {
        await page.goto('/')
        await expect(page.getByRole('heading', { name: 'Bases' })).toBeVisible()
        await expectAccessible(page, 'bases in the dark theme')
        await page.goto(`/bases/${base.baseId}/tables/${base.tableId}/views/${base.viewId}`)
        await expect(page.getByRole('grid')).toBeVisible()
        await expectAccessible(page, 'grid in the dark theme')
      } finally {
        await page.emulateMedia({ colorScheme: 'light' })
      }
    })

    test('reduced motion is respected', async () => {
      await page.emulateMedia({ reducedMotion: 'reduce' })
      try {
        await page.goto('/')
        const duration = await page.evaluate(() => {
          const probe = document.createElement('div')
          probe.style.transition = 'opacity 5s'
          document.body.append(probe)
          const value = getComputedStyle(probe).transitionDuration
          probe.remove()
          return value
        })
        expect(Number.parseFloat(duration)).toBeLessThan(0.1)
      } finally {
        await page.emulateMedia({ reducedMotion: 'no-preference' })
      }
    })

    test('second factor prompt', async () => {
      await page.goto('/')
      await accountMenu(page, 'Account')
      const account = page.getByRole('dialog', { name: 'Account' })
      await account.getByRole('button', { name: 'Set up', exact: true }).click()
      const key = (await account.locator('code').first().textContent()) ?? ''
      await expectAccessible(page, 'account two-factor setup')
      await awayFromStepEdge()
      await account.getByLabel('Six-digit code').fill(totpCode(key, -1))
      await account.getByRole('button', { name: 'Turn on', exact: true }).click()
      const codes = account.getByRole('list', { name: 'Recovery codes' })
      await expect(codes.getByRole('listitem')).toHaveCount(10)
      await account.getByRole('button', { name: 'I saved them' }).click()
      await account.getByRole('button', { name: 'Close' }).click()

      const fresh = await context.browser()?.newContext({ locale: 'en-US' })
      if (!fresh) throw new Error('Expected a browser')
      try {
        const visitor = await fresh.newPage()
        await visitor.goto('/sign-in')
        await visitor.getByLabel('Email address').fill(ADMIN.email)
        await visitor.getByLabel('Password').fill(ADMIN.password)
        await visitor.getByRole('button', { name: 'Sign in', exact: true }).click()
        await expect(visitor.getByRole('heading', { name: 'Confirm it is you' })).toBeVisible()
        await expectAccessible(visitor, 'second factor prompt')
        await awayFromStepEdge()
        await visitor.getByLabel('Code from your authenticator app').fill(totpCode(key, 1))
        await visitor.getByRole('button', { name: 'Verify' }).click()
        await expect(visitor.getByRole('heading', { name: 'Bases' })).toBeVisible()
        // Off again: the page editor's flow signs in with the password alone.
        const off = await visitor.request.delete('/api/v1/auth/two-factor/totp')
        expect(off.status()).toBe(204)
      } finally {
        await fresh.close()
      }
    })
  })
