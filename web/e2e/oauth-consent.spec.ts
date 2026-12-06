import { createHash, randomBytes } from 'node:crypto'
import AxeBuilder from '@axe-core/playwright'
import { expect, test } from '@playwright/test'
import { createTeamBase, signInWithPassword } from './team-flow'

// M6-A14: the whole OAuth flow through the browser, as a hosted AI client
// goes through it: register, authorize, sign in, consent, code, token, use,
// disconnect. It is written against the contract (docs of section 7 and the
// OAuth server of M6-A13) and stays off until the lead has merged A13 into the
// integration branch and set the instance up for it: DESKDB_PUBLIC_ORIGIN as
// an https address, `mcp.enabled` and `oauth.enabled` on.
const ADMIN = { email: 'ada@example.org', password: 'correct horse battery staple' }
const CALLBACK = 'http://127.0.0.1:38917/callback'

function pkce() {
  const verifier = randomBytes(32).toString('base64url')
  const challenge = createHash('sha256').update(verifier).digest('base64url')
  return { verifier, challenge }
}

test.describe('OAuth consent and connected apps', () => {
  // OAuth turns on only with an https public origin; the end-to-end server
  // runs on http://localhost. The Go integration tests run the same flow
  // (internal/integration/oauth_test.go); this spec runs against an https
  // instance with DESKDB_E2E_OAUTH=1.
  test.skip(
    !process.env.DESKDB_E2E_OAUTH,
    'needs an instance with an https public origin (DESKDB_E2E_OAUTH=1)',
  )

  test('a client is connected, used and disconnected', async ({ page, request, baseURL }) => {
    // The administrator turns the feature on and prepares one base.
    await signInWithPassword(page, ADMIN)
    const on = await page.request.patch('/api/v1/admin/settings', {
      data: { values: { 'mcp.enabled': true, 'oauth.enabled': true } },
    })
    expect(on.ok()).toBe(true)
    const team = await createTeamBase(page, 'OAuth flow base')

    // The client registers itself and starts the authorization in a new browser context.
    const registered = await request.post('/oauth/register', {
      data: {
        client_name: 'Flow test client',
        redirect_uris: [CALLBACK],
        token_endpoint_auth_method: 'none',
        grant_types: ['authorization_code', 'refresh_token'],
        response_types: ['code'],
        scope: 'read records',
      },
    })
    expect(registered.ok()).toBe(true)
    const { client_id: clientId } = (await registered.json()) as { client_id: string }
    const { verifier, challenge } = pkce()
    const authorize = new URL('/oauth/authorize', baseURL)
    authorize.search = new URLSearchParams({
      response_type: 'code',
      client_id: clientId,
      redirect_uri: CALLBACK,
      code_challenge: challenge,
      code_challenge_method: 'S256',
      scope: 'read records',
      state: 'xyz',
      resource: new URL('/mcp', baseURL).href,
    }).toString()

    // A person who is signed out signs in first and comes back to the same request.
    const person = await page.context().browser()?.newContext({ locale: 'en-US' })
    if (!person) throw new Error('Expected a browser')
    const consent = await person.newPage()
    let code = ''
    await consent.route(`${CALLBACK}**`, async (route) => {
      const url = new URL(route.request().url())
      expect(url.searchParams.get('state')).toBe('xyz')
      code = url.searchParams.get('code') ?? ''
      await route.fulfill({ status: 200, body: 'ok' })
    })
    await consent.goto(authorize.href)
    await expect(consent).toHaveURL(/\/sign-in/)
    await consent.getByLabel('Email address').fill(ADMIN.email)
    await consent.getByLabel('Password').fill(ADMIN.password)
    await consent.getByRole('button', { name: 'Sign in', exact: true }).click()
    await expect(consent).toHaveURL(/\/oauth\/consent\?request=/)

    // The page names the client and the host in full; nothing is chosen yet.
    // It registered itself, so the heading does not take its name for granted.
    await expect(
      consent.getByRole('heading', {
        name: 'An app that calls itself “Flow test client” asks to use DeskDB for you.',
      }),
    ).toBeVisible()
    await expect(consent.getByTestId('identified-by')).toHaveText('Registered itself, not verified')
    await expect(consent.getByTestId('redirect-host')).toHaveText('127.0.0.1:38917')
    await expect(consent.locator('img')).toHaveCount(0)
    const results = await new AxeBuilder({ page: consent })
      .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'])
      .analyze()
    expect(
      results.violations.filter((v) => v.impact === 'serious' || v.impact === 'critical'),
    ).toEqual([])
    await expect(consent.getByLabel('OAuth flow base')).not.toBeChecked()
    await expect(consent.getByLabel('Add and change records')).not.toBeChecked()

    // Approve needs a base, then a click, and sends the browser back with a code.
    await consent.getByRole('button', { name: 'Approve' }).click()
    await expect(consent.getByRole('alert')).toContainText('at least one base')
    await consent.getByLabel('OAuth flow base').check()
    await consent.getByRole('button', { name: 'Approve' }).click()
    await expect.poll(() => code).not.toBe('')

    // The code becomes a token that reaches only the chosen base, read only.
    const token = await request.post('/oauth/token', {
      form: {
        grant_type: 'authorization_code',
        code,
        redirect_uri: CALLBACK,
        client_id: clientId,
        code_verifier: verifier,
        resource: new URL('/mcp', baseURL).href,
      },
    })
    expect(token.ok()).toBe(true)
    const { access_token: access } = (await token.json()) as { access_token: string }
    const read = await request.get(`/api/v1/bases/${team.baseId}/overview`, {
      headers: { Authorization: `Bearer ${access}` },
    })
    expect(read.ok()).toBe(true)

    // The person sees the app under Account and disconnects it.
    await consent.goto('/')
    await consent.getByRole('button', { name: /Account/ }).click()
    const dialog = consent.getByRole('dialog')
    await expect(dialog.getByText('Flow test client')).toBeVisible()
    await dialog.getByRole('button', { name: 'Disconnect Flow test client' }).click()
    await expect(dialog.getByText('No app is connected.')).toBeVisible()
    const after = await request.get(`/api/v1/bases/${team.baseId}/overview`, {
      headers: { Authorization: `Bearer ${access}` },
    })
    expect(after.status()).toBe(401)
    await person.close()
  })

  test('a denied request goes back to the client with an error', async ({
    page,
    request,
    baseURL,
  }) => {
    await signInWithPassword(page, ADMIN)
    const registered = await request.post('/oauth/register', {
      data: {
        client_name: 'Denied client',
        redirect_uris: [CALLBACK],
        token_endpoint_auth_method: 'none',
      },
    })
    const { client_id: clientId } = (await registered.json()) as { client_id: string }
    const { challenge } = pkce()
    const authorize = new URL('/oauth/authorize', baseURL)
    authorize.search = new URLSearchParams({
      response_type: 'code',
      client_id: clientId,
      redirect_uri: CALLBACK,
      code_challenge: challenge,
      code_challenge_method: 'S256',
      scope: 'read',
      state: 'abc',
      resource: new URL('/mcp', baseURL).href,
    }).toString()
    let error = ''
    await page.route(`${CALLBACK}**`, async (route) => {
      error = new URL(route.request().url()).searchParams.get('error') ?? ''
      await route.fulfill({ status: 200, body: 'ok' })
    })
    await page.goto(authorize.href)
    await expect(page).toHaveURL(/\/oauth\/consent\?request=/)
    await page.getByRole('button', { name: 'Deny' }).click()
    await expect.poll(() => error).toBe('access_denied')
  })

  test('an unknown request shows a plain page', async ({ page }) => {
    await signInWithPassword(page, ADMIN)
    await page.goto('/oauth/consent?request=does-not-exist')
    await expect(
      page.getByRole('heading', { name: 'This request is no longer valid' }),
    ).toBeVisible()
    await expect(page.getByRole('link', { name: 'Open DeskDB' })).toHaveAttribute('href', '/')
  })
})
