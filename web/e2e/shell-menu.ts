import type { Page } from '@playwright/test'

/** Picks an entry of the workspace menu in the header (Members, Audit log, Trash). */
export async function workspaceMenu(page: Page, item: string) {
  await page.getByRole('button', { name: 'Workspace menu' }).click()
  await page.getByRole('menuitem', { name: item, exact: true }).click()
}

/** Picks an entry of the account menu behind the avatar (Account, API tokens, Sign out). */
export async function accountMenu(page: Page, item: string) {
  await page.getByRole('button', { name: /, Account$/ }).click()
  await page.getByRole('menuitem', { name: item, exact: true }).click()
}
