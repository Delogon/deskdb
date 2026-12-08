import { expect, type Page } from '@playwright/test'

/**
 * Builds an automation in the visual builder, test-runs it with a sample
 * record, turns it on, and sees a real run in its history after a record is
 * created (issue #54).
 */
export async function verifyAutomations(page: Page, baseId: string) {
  const overview = await page.request.get(`/api/v1/bases/${baseId}/overview`)
  expect(overview.ok()).toBe(true)
  const tables: { id: string; name: string }[] = (await overview.json()).tables
  const table = tables.find((t) => t.name === 'Table 1')
  if (!table) throw new Error('Expected the table "Table 1"')

  await page.goto(`/bases/${baseId}`)
  await page.getByRole('button', { name: 'More base actions' }).click()
  await page.getByRole('menuitem', { name: 'Automations', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Automations' })
  await expect(dialog).toBeVisible()
  await dialog.getByRole('button', { name: 'New automation' }).click()

  // The trigger: a record is created in Table 1.
  await dialog.getByLabel('Name', { exact: true }).fill('Announce new rows')
  await dialog.getByRole('combobox', { name: 'When', exact: true }).selectOption('record.created')
  await dialog
    .getByRole('combobox', { name: 'Table', exact: true })
    .selectOption({ label: 'Table 1' })

  // One step, chosen and filled with the keyboard: notify a member, with a
  // reference to the trigger's record in the message.
  const stepType = dialog.getByRole('combobox', { name: 'Step type' })
  await stepType.focus()
  await stepType.selectOption('user.notify')
  await dialog.getByRole('button', { name: 'Add step' }).press('Enter')
  const step = dialog.getByRole('region', { name: 'Step 1: Notify members in the app' })
  await expect(step).toBeVisible()
  // The members load in the background; without them the step starts with
  // no recipient, so add one.
  const recipient = step.getByLabel('Step 1, recipient 1', { exact: true })
  if ((await recipient.count()) === 0) {
    await step.getByRole('button', { name: 'Add recipient' }).click()
  }
  await expect(recipient.locator('option', { hasText: '@' }).first()).toBeAttached()
  const member = await recipient.locator('option', { hasText: '@' }).first().getAttribute('value')
  await recipient.selectOption(member ?? '')
  await step.getByLabel('Step 1: Title', { exact: true }).fill('Automation smoke')
  await step.getByLabel('Step 1: Message', { exact: true }).fill('New row')
  await step
    .getByLabel('Insert a reference into Step 1: Message')
    .selectOption({ label: 'Trigger: record ID' })
  await expect(step.getByLabel('Step 1: Message', { exact: true })).toHaveValue(
    'New row {{trigger.record.id}}',
  )
  await dialog.getByRole('button', { name: 'Create automation' }).click()
  await expect(dialog.getByRole('heading', { name: 'Edit Announce new rows' })).toBeVisible()

  // A test run uses a sample record, as the tester, while the automation is off.
  await dialog.getByRole('button', { name: 'Run test' }).click()
  const result = dialog.getByRole('status').filter({ hasText: 'Step 1' })
  await expect(result).toContainText('Succeeded')

  // Turned on, it runs for a new record.
  await dialog.getByLabel('On', { exact: true }).check()
  // The record below must come after the automation was turned on: the page's
  // requests are paced, so wait for the save to be answered.
  const turnedOn = page.waitForResponse(
    (r) => r.request().method() === 'PATCH' && /\/api\/v1\/automations\/[^/]+$/.test(r.url()),
  )
  await dialog.getByRole('button', { name: 'Save automation' }).click()
  expect((await turnedOn).ok()).toBe(true)
  await expect(dialog.getByRole('button', { name: 'Save automation' })).toBeEnabled()
  const created = await page.request.post(`/api/v1/tables/${table.id}/records`, {
    data: { records: [{ values: {} }] },
  })
  expect(created.ok()).toBe(true)

  await dialog.getByRole('button', { name: 'Run history' }).click()
  const runs = dialog.getByRole('listitem')
  await expect(async () => {
    // The history refreshes every few seconds; a real run is not a test.
    await expect(runs.filter({ hasText: 'Succeeded' }).filter({ hasNotText: 'Test' })).toHaveCount(
      1,
    )
  }).toPass({ timeout: 30_000 })
  await expect(runs.filter({ hasText: 'Test' })).toHaveCount(1)
  await runs.filter({ hasNotText: 'Test' }).getByRole('button').click()
  await expect(dialog.getByText('Step 1: Notify members in the app')).toBeVisible()

  const inbox = await page.request.get('/api/v1/notifications')
  expect(inbox.ok()).toBe(true)
  const items: { kind: string; title: string }[] = (await inbox.json()).items
  expect(
    items.filter((n) => n.kind === 'automationNotify' && n.title === 'Automation smoke'),
  ).toHaveLength(2)

  await dialog.getByRole('button', { name: 'Close' }).click()
  await expect(dialog).toBeHidden()
}
