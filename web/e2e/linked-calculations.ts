import { expect, type Page } from '@playwright/test'

export async function verifyLinkedCalculations(page: Page, otherTab: Page, baseId: string) {
  const viewURL = page.url()
  const origin = new URL(viewURL).origin
  const createTable = async (name: string) => {
    const response = await page.request.post(`/api/v1/bases/${baseId}/tables`, { data: { name } })
    expect(response.ok()).toBe(true)
    const table: {
      id: string
      fields: { id: string; isPrimary: boolean }[]
      views: { id: string }[]
    } = await response.json()
    const primary = table.fields.find((field) => field.isPrimary)
    if (!primary || !table.views[0]) throw new Error('Expected the primary field and grid view')
    return {
      ...table,
      primary: primary.id,
      api: `/api/v1/tables/${table.id}`,
      url: `${origin}/bases/${baseId}/tables/${table.id}/views/${table.views[0].id}`,
    }
  }
  const addField = async (url: string, name: string, type: string, options: object) => {
    const response = await page.request.post(`${url}/fields`, { data: { name, type, options } })
    expect(response.ok()).toBe(true)
    return ((await response.json()) as { id: string }).id
  }
  const addRecord = async (url: string, values: Record<string, string | string[] | number>) => {
    const response = await page.request.post(`${url}/records`, { data: { records: [{ values }] } })
    expect(response.ok()).toBe(true)
    return ((await response.json()) as { id: string }[])[0].id
  }

  const cities = await createTable('Cities')
  const people = await createTable('People')
  const tasks = await createTable('Linked tasks')
  const cityLink = await addField(people.api, 'Cities', 'link', { targetTableId: cities.id })
  const cityName = await addField(people.api, 'City name', 'lookup', {
    linkFieldId: cityLink,
    targetFieldId: cities.primary,
    mode: 'first',
  })
  const peopleLink = await addField(tasks.api, 'People', 'link', { targetTableId: people.id })
  await addField(tasks.api, 'Person city', 'lookup', {
    linkFieldId: peopleLink,
    targetFieldId: cityName,
    mode: 'first',
  })
  const divisor = await addField(tasks.api, 'Divisor', 'number', {})
  await addField(tasks.api, 'Ratio', 'formula', { formula: '12 / {Divisor}' })
  const view = await page.request.patch(`/api/v1/views/${tasks.views[0].id}`, {
    data: {
      config: {
        columns: {
          hidden: tasks.fields.filter((field) => !field.isPrimary).map((field) => field.id),
        },
      },
    },
  })
  expect(view.ok()).toBe(true)
  const city = await addRecord(cities.api, { [cities.primary]: 'Berlin' })
  await addRecord(people.api, { [people.primary]: 'Ada Lovelace', [cityLink]: [city] })
  const task = await addRecord(tasks.api, { [tasks.primary]: 'Linked task', [divisor]: 0 })

  await page.goto(tasks.url)
  await expect(page.getByRole('table', { name: 'Linked tasks' })).toBeVisible()
  await expect(page.getByText('Live', { exact: true })).toBeVisible()
  const selection = page.locator('[data-grid-cell="0:1"]')
  const lookup = page.locator('[data-grid-cell="0:2"]')
  const picker = page.getByRole('dialog', { name: 'Link records for People' })
  const input = picker.getByRole('combobox', { name: 'Search records to link' })
  const openPicker = async () => {
    await selection.click()
    await selection.press('Enter')
    await expect(input).toBeFocused()
  }
  const done = () => picker.getByRole('button', { name: 'Done' }).click()
  await openPicker()
  await input.fill('Ada Love')
  await picker.getByRole('option', { name: 'Ada Lovelace' }).click()
  await done()
  await expect(selection).toContainText('Ada Lovelace')
  await expect(lookup).toContainText('Berlin')

  // This table reaches the city through People, so following People alone is
  // insufficient. The edit in the other tab should update the visible lookup.
  const changed = await otherTab.request.patch(`${cities.api}/records`, {
    data: { records: [{ id: city, values: { [cities.primary]: 'Hamburg' } }] },
  })
  expect(changed.ok()).toBe(true)
  await expect(lookup).toContainText('Hamburg')

  await openPicker()
  await input.fill('Grace Hopper')
  const createGrace = picker.getByRole('button', { name: 'Create “Grace Hopper”' })
  await expect(createGrace).toBeVisible()
  await createGrace.click()
  await expect(picker.getByRole('button', { name: 'Unlink Grace Hopper' })).toBeVisible()
  await picker.getByRole('button', { name: 'Unlink Ada Lovelace' }).click()
  await done()
  await expect(selection).toContainText('Grace Hopper')
  await expect(selection).not.toContainText('Ada Lovelace')
  await expect(lookup).not.toContainText('Hamburg')
  await page.reload()
  await expect(selection).toContainText('Grace Hopper')

  const ratio = page.locator('[data-grid-cell="0:4"]')
  await expect(ratio).toHaveText('Division by zero.')
  await expect(ratio).toHaveAttribute('aria-invalid', 'true')
  await page.getByRole('button', { name: 'Expand record 1' }).click()
  const drawer = page.getByRole('dialog', { name: 'Linked task' })
  await expect(drawer.getByText('Division by zero.')).toBeVisible()
  const repaired = await otherTab.request.patch(`${tasks.api}/records`, {
    data: { records: [{ id: task, values: { [divisor]: 3 } }] },
  })
  expect(repaired.ok()).toBe(true)
  await expect(drawer.getByText('Division by zero.')).toHaveCount(0)
  await expect(drawer.getByText('4', { exact: true })).toBeVisible()
  await drawer.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(ratio).toHaveText('4')
  await expect(ratio).not.toHaveAttribute('aria-invalid', 'true')
  await page.goto(viewURL)
}
