import AxeBuilder from '@axe-core/playwright'
import { expect, type Page, test } from '@playwright/test'

// Builds a page from nothing in the page editor, as somebody would who has
// not read any documentation. Runs after the smoke flow, like the
// accessibility checks, and signs in as the administrator it created.
const ADMIN = { email: 'ada@example.org', password: 'correct horse battery staple' }

type Values = Record<string, string | number | string[]>

/** A base of products with their parts and orders, and an empty page in it. */
async function createWorkshop(page: Page) {
  const call = async <T>(path: string, data?: object): Promise<T> => {
    const response = data
      ? await page.request.post(`/api/v1${path}`, { data })
      : await page.request.get(`/api/v1${path}`)
    expect(response.ok(), `${path}: ${response.status()}`).toBe(true)
    return response.json()
  }
  const list = await call<{ id: string }[] | { workspaces: { id: string }[] }>('/workspaces')
  const workspace = (Array.isArray(list) ? list : list.workspaces)[0]
  const base = await call<{ id: string }>(`/workspaces/${workspace?.id}/bases`, {
    name: 'Workshop',
  })
  const table = async (name: string) => {
    const made = await call<{ id: string; fields: { id: string; isPrimary: boolean }[] }>(
      `/bases/${base.id}/tables`,
      { name },
    )
    return { id: made.id, name: made.fields.find((field) => field.isPrimary)?.id ?? '' }
  }
  const field = async (tableId: string, name: string, type: string, options: object = {}) =>
    (await call<{ id: string }>(`/tables/${tableId}/fields`, { name, type, options })).id
  const add = (tableId: string, records: Values[]) =>
    call<{ id: string }[]>(`/tables/${tableId}/records`, {
      records: records.map((values) => ({ values })),
    })
  const products = await table('Products')
  const parts = await table('Parts')
  const lines = await table('Bill of materials')
  const orders = await table('Orders')
  const cost = await field(parts.id, 'Cost', 'number')
  const ofProduct = await field(lines.id, 'Product', 'link', { targetTableId: products.id })
  const ofPart = await field(lines.id, 'Part', 'link', { targetTableId: parts.id })
  const quantity = await field(lines.id, 'Quantity', 'number')
  const ordered = await field(orders.id, 'Ordered on', 'date')
  const [house, box] = await add(products.id, [
    { [products.name]: 'Bird house' },
    { [products.name]: 'Tool box' },
  ])
  const [plank, screw] = await add(parts.id, [
    { [parts.name]: 'Plank', [cost]: 3 },
    { [parts.name]: 'Screw', [cost]: 1 },
  ])
  const line = (product = '', part = '', count = 0) => ({
    [lines.name]: 'Line',
    [ofProduct]: [product],
    [ofPart]: [part],
    [quantity]: count,
  })
  await add(lines.id, [
    line(house?.id, plank?.id, 6),
    line(house?.id, screw?.id, 24),
    line(box?.id, plank?.id, 1),
  ])
  await add(
    orders.id,
    Array.from({ length: 12 }, (_, index) => ({
      [orders.name]: `Order ${index + 1}`,
      [ordered]: `2026-0${1 + (index % 6)}-1${index % 10}`,
    })),
  )
  const made = await call<{ id: string }>(`/bases/${base.id}/pages`, { name: 'Shop floor' })
  return `/bases/${base.id}/pages/${made.id}`
}

async function expectAccessible(page: Page, label: string) {
  const { violations, passes } = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'])
    .analyze()
  expect(passes.length).toBeGreaterThan(5)
  expect(
    violations
      .filter(({ impact }) => impact === 'serious' || impact === 'critical')
      .map(({ id, nodes }) => `${id}: ${nodes[0]?.html}`),
    label,
  ).toEqual([])
}

test('a page is built from nothing in the editor', async ({ page }) => {
  test.setTimeout(120_000)
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))
  await page.goto('/sign-in')
  await page.getByLabel('Email address').fill(ADMIN.email)
  await page.getByLabel('Password').fill(ADMIN.password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'Bases' })).toBeVisible()
  const address = await createWorkshop(page)

  await page.goto(address)
  await page.getByRole('button', { name: 'Edit page' }).click()
  await expect(page).toHaveURL(/edit=1/)
  const dialog = page.getByRole('dialog')
  const add = async (kind: string) => {
    await page.getByRole('button', { name: 'Add block', exact: true }).click()
    await dialog.getByRole('button', { name: new RegExp(`^${kind}`) }).click()
  }
  const handle = (kind: string) => page.getByRole('button', { name: new RegExp(`\\(${kind}\\)$`) })

  await test.step('a record with the filter that chooses it', async () => {
    await add('Record')
    await dialog.getByLabel('Which table?').selectOption({ label: 'Products' })
    await dialog.getByRole('button', { name: 'Add', exact: true }).click()
    await expect(handle('Record')).toBeFocused()
    await expect(handle('Filter')).toBeVisible()
  })
  await test.step('a list, a chart and totals', async () => {
    await add('List')
    await dialog.getByRole('button', { name: 'Orders' }).click()
    await expect(page.getByText('12 records')).toBeVisible()
    await add('Chart')
    await dialog.getByRole('button', { name: 'Orders' }).click()
    await expect(handle('Chart')).toBeFocused()
    await add('Totals')
    await dialog.getByLabel('Which table?').selectOption({ label: 'Products' })
    // The page has a variable for a product by now, and the block takes it.
    await expect(dialog.getByRole('radio', { checked: true })).toHaveAccessibleName(/products/)
    await dialog.getByRole('button', { name: 'Add', exact: true }).click()
    await expect(page.getByText('Choose a record to see its totals.')).toBeVisible()
  })
  await test.step('the filter works while the page is edited', async () => {
    await page.getByRole('combobox', { name: /Products/ }).fill('Bird')
    await page.getByRole('option', { name: 'Bird house' }).click()
    const totals = page.getByRole('group', { name: 'Totals' })
    // 6 planks for 3 and 24 screws for 1.
    await expect(totals.getByText('42')).toBeVisible()
  })
  await test.step('move with the mouse, resize with the keyboard', async () => {
    const chart = page.locator('[data-editor-block]', { has: handle('Chart') })
    await chart.scrollIntoViewIfNeeded()
    const box = await chart.boundingBox()
    if (!box) throw new Error('Expected the chart')
    await page.mouse.move(box.x + 60, box.y + 120)
    await page.mouse.down()
    await page.mouse.move(box.x + 60 + box.width + 12, box.y + 120, { steps: 6 })
    await page.mouse.up()
    await expect(chart).toHaveCSS('grid-column', '7 / span 6')
    await handle('Chart').focus()
    await page.keyboard.press('Shift+ArrowLeft')
    await expect(chart).toHaveCSS('grid-column', '7 / span 5')
    await expect(page.getByText(/column 7, .* 5 wide/)).toBeAttached()
  })
  await expectAccessible(page, 'the editor')
  await page.emulateMedia({ colorScheme: 'dark' })
  await expectAccessible(page, 'the editor in the dark')
  await page.emulateMedia({ colorScheme: 'light' })

  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByText('Saved as version 2.')).toBeVisible()
  await page.reload()
  await expect(handle('Chart')).toBeVisible()
  await page.getByRole('button', { name: 'Close editor' }).click()
  await expect(page).not.toHaveURL(/edit=1/)
  await expect(page.locator('[data-block]')).toHaveCount(5)
  await expect(page.getByRole('region', { name: 'Totals' }).getByText('42')).toBeVisible()

  await test.step('Tab leaves a list, the arrow keys move inside it', async () => {
    const grid = page.getByRole('grid')
    const cell = (at: string) => grid.locator(`[data-grid-cell="${at}"]`)
    await cell('0:0').focus()
    await page.keyboard.press('ArrowDown')
    await expect(cell('1:0')).toBeFocused()
    await page.keyboard.press('Space')
    await expect(page.getByRole('dialog')).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page.getByRole('dialog')).toBeHidden()
    await cell('1:0').focus()
    const inside = () =>
      page.evaluate(() => Boolean(document.activeElement?.closest('[role="grid"]')))
    await page.keyboard.press('Tab')
    expect(await inside()).toBe(false)
    await page.keyboard.press('Shift+Tab')
    await expect(cell('1:0')).toBeFocused()
    await page.keyboard.press('Shift+Tab')
    expect(await inside()).toBe(false)
  })
  await test.step('a chart of five rows shows its legend', async () => {
    const chart = page.locator('[data-block]', { has: page.getByTestId('chart-summary') })
    const legend = chart.getByRole('list')
    const box = await chart.boundingBox()
    const names = await legend.boundingBox()
    if (!box || !names) throw new Error('Expected the chart and its legend')
    expect(names.y + names.height).toBeLessThanOrEqual(box.y + box.height)
  })
  // 640 by 450 is 1280 by 900 at 200% zoom; 375 is a phone.
  for (const [width, height] of [
    [640, 450],
    [375, 740],
  ] as const) {
    await test.step(`the editor at ${width} by ${height}`, async () => {
      await page.setViewportSize({ width, height })
      await page.goto(`${address}?edit=1`)
      const toolbar = page.getByRole('toolbar', { name: 'Page editor' })
      await expect(handle('Chart')).toBeVisible()
      // One row of controls, and most of the rest is the page.
      expect((await toolbar.boundingBox())?.height).toBeLessThan(70)
      const canvas = page.getByRole('region', { name: 'Page', exact: true })
      expect((await canvas.boundingBox())?.height).toBeGreaterThan(120)
      await expect(page.getByRole('complementary', { name: 'Properties' })).toHaveCount(0)

      await handle('Chart').focus()
      await page.keyboard.press('Enter')
      // The properties are a sheet over the whole window.
      expect((await dialog.boundingBox())?.height).toBeGreaterThan(height - 2)
      await expect(dialog.getByLabel('Width')).toBeVisible()
      await expectAccessible(page, `the properties at ${width}`)
      await page.keyboard.press('Escape')
      await expect(dialog).toBeHidden()
      await expect(handle('Chart')).toBeFocused()

      // Moving a block with the keyboard does not open the sheet.
      await page.keyboard.press('ArrowUp')
      await expect(dialog).toBeHidden()

      await toolbar.getByRole('button', { name: 'More actions' }).click()
      await page.getByRole('menuitem', { name: 'Undo' }).click()
      await toolbar.getByRole('button', { name: 'More actions' }).click()
      await page.getByRole('menuitem', { name: 'Version history' }).click()
      await dialog.getByRole('button', { name: /^Version 1/ }).click()
      // The sheet gets out of the way of the version that it shows.
      await expect(dialog).toBeHidden()
      await expect(page.getByRole('button', { name: 'Restore this version' })).toBeFocused()
      await page.getByRole('button', { name: 'Back to editing' }).click()
      await expect(toolbar.getByRole('button', { name: 'More actions' })).toBeFocused()
      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth - window.innerWidth,
      )
      expect(overflow).toBeLessThanOrEqual(0)
      await expectAccessible(page, `the editor at ${width}`)
    })
  }
  expect(errors).toEqual([])
})
