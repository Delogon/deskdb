import { createServer } from 'node:http'
import { type Browser, expect, type Page } from '@playwright/test'

async function embedHost() {
  let sharedURL = ''
  const server = createServer((_request, response) => {
    response.setHeader('Content-Type', 'text/html; charset=utf-8')
    response.end(`<!doctype html><iframe title="Shared view" src="${sharedURL}"></iframe>`)
  })
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', resolve)
  })
  const address = server.address()
  if (!address || typeof address === 'string') throw new Error('Expected a loopback port')
  return {
    origin: `http://127.0.0.1:${address.port}`,
    share: (url: string) => {
      sharedURL = url
    },
    close: () => server.close(),
  }
}

export async function verifyPublicSharing(
  owner: Page,
  browser: Browser,
  tableId: string,
  credentials: { email: string; password: string },
) {
  const anonymous = await browser.newContext({ locale: 'en-US' })
  const allowed = await embedHost()
  const denied = await embedHost()
  try {
    const page = await anonymous.newPage()
    const tableUrl = `/api/v1/tables/${tableId}`
    const table = await owner.request.get(tableUrl)
    expect(table.ok()).toBe(true)
    const fields: { id: string; isPrimary: boolean }[] = (await table.json()).fields
    const primary = fields.find((field) => field.isPrimary)
    if (!primary) throw new Error('Expected the primary field')

    const form = await owner.request.post(`${tableUrl}/views`, {
      data: { name: 'Public smoke intake', kind: 'form' },
    })
    expect(form.ok()).toBe(true)
    const { id: formId } = (await form.json()) as { id: string }
    const formUrl = `/api/v1/views/${formId}`
    const configured = await owner.request.patch(formUrl, {
      data: {
        config: {
          form: { fields: [{ fieldId: primary.id, label: 'Response title', required: true }] },
        },
      },
    })
    expect(configured.ok()).toBe(true)

    const publishForm = async (data: { responseCap?: number; requireSignIn?: boolean }) => {
      const result = await owner.request.post(`${formUrl}/form-link`, { data })
      expect(result.ok()).toBe(true)
      return new URL(((await result.json()) as { path: string }).path, owner.url()).href
    }
    const fillForm = async (title: string) => {
      await page.getByLabel('Response title').fill(title)
      await page.getByRole('button', { name: 'Submit', exact: true }).click()
      await expect(page.getByText('Thank you. Your response has been submitted.')).toBeVisible()
    }
    const closedForm = page.getByText('This form is closed or no longer available.')
    const capped = await publishForm({ responseCap: 1 })
    await page.goto(capped)
    await fillForm('Public smoke response')
    await page.reload()
    await expect(closedForm).toBeVisible()

    const signedIn = await publishForm({ requireSignIn: true })
    await page.goto(signedIn)
    await expect(page.getByRole('heading', { name: 'Sign in to complete this form' })).toBeVisible()
    await page.getByLabel('Email').fill(credentials.email)
    await page.getByLabel('Password').fill(credentials.password)
    await page.getByRole('button', { name: 'Sign in', exact: true }).click()
    await fillForm('Signed-in smoke response')
    expect((await owner.request.delete(`${formUrl}/form-link`)).status()).toBe(204)
    await page.reload()
    await expect(closedForm).toBeVisible()

    const grid = await owner.request.post(`${tableUrl}/views`, {
      data: { name: 'Public smoke results', kind: 'grid' },
    })
    expect(grid.ok()).toBe(true)
    const { id: gridViewId } = (await grid.json()) as { id: string }
    const viewLinkUrl = `/api/v1/views/${gridViewId}/link`
    const password = 'public smoke password'
    const shared = await owner.request.post(viewLinkUrl, {
      data: { password, embedOrigins: [allowed.origin] },
    })
    expect(shared.ok()).toBe(true)
    const sharedURL = new URL(((await shared.json()) as { path: string }).path, owner.url()).href

    await anonymous.clearCookies()
    await page.goto(sharedURL)
    await expect(page.getByText('Enter the password to view this link.')).toBeVisible()
    await expect(page.getByText('Public smoke response')).toHaveCount(0)
    await page.locator('input[name=password]').fill(password)
    await page.getByRole('button', { name: 'View', exact: true }).click()
    await expect(page.getByText('Public smoke response', { exact: true })).toBeVisible()

    allowed.share(sharedURL)
    denied.share(sharedURL)
    await page.goto(allowed.origin)
    const iframe = page.frameLocator('iframe[title="Shared view"]')
    await expect(iframe.getByText('Enter the password to view this link.')).toBeVisible()
    await iframe.locator('input[name=password]').fill(password)
    await iframe.getByRole('button', { name: 'View', exact: true }).click()
    await expect(iframe.getByText('Public smoke response', { exact: true })).toBeVisible()

    const blocked = page.waitForEvent('console', {
      timeout: 10_000,
      predicate: (message) =>
        message.type() === 'error' && message.text().includes('frame-ancestors'),
    })
    await page.goto(denied.origin)
    await blocked
    await expect(iframe.getByText('Enter the password to view this link.')).toHaveCount(0)

    expect((await owner.request.delete(viewLinkUrl)).status()).toBe(204)
    const revoked = await page.goto(sharedURL)
    expect(revoked?.status()).toBe(404)
  } finally {
    await anonymous.close()
    allowed.close()
    denied.close()
  }
}
