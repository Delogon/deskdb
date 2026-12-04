import { type Browser, expect, type Page } from '@playwright/test'

/**
 * Registers a passkey with Chromium's virtual authenticator, signs in with
 * the passkey alone, and then signs in with the password and the passkey as
 * the second factor. WebAuthn needs a domain as relying party, so the server
 * runs at localhost for the end-to-end tests.
 */
export async function verifyPasskeys(
  browser: Browser,
  credentials: { email: string; password: string },
) {
  const context = await browser.newContext({ locale: 'en-US' })
  try {
    const page = await context.newPage()
    const cdp = await context.newCDPSession(page)
    await cdp.send('WebAuthn.enable')
    await cdp.send('WebAuthn.addVirtualAuthenticator', {
      options: {
        protocol: 'ctap2',
        transport: 'internal',
        hasResidentKey: true,
        hasUserVerification: true,
        isUserVerified: true,
        automaticPresenceSimulation: true,
      },
    })

    await signInWithPassword(page, credentials)
    await expect(page.getByRole('heading', { name: 'Bases' })).toBeVisible()

    // Add a passkey from the account dialog. The sign-in above is recent, so
    // no confirmation is asked for.
    await page.getByRole('button', { name: 'Account', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: 'Account' })
    await expect(dialog.getByText('Two-factor authentication')).toBeVisible()
    await dialog.getByLabel('Passkey name').fill('Virtual key')
    await dialog.getByRole('button', { name: 'Add a passkey' }).click()

    // The first factor comes with recovery codes, shown once.
    const codes = dialog.getByRole('list', { name: 'Recovery codes' })
    await expect(codes.getByRole('listitem')).toHaveCount(10)
    await dialog.getByRole('button', { name: 'I saved them' }).click()
    await expect(dialog.getByText('Virtual key')).toBeVisible()
    await expect(dialog.getByText('10 of 10 left')).toBeVisible()
    await dialog.getByRole('button', { name: 'Close' }).click()

    // A passkey alone signs in.
    await page.getByRole('button', { name: 'Sign out' }).click()
    await expect(page).toHaveURL(/\/sign-in$/)
    await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
    await expect(page).toHaveURL(/\/$/)
    await expect(page.getByRole('heading', { name: 'Bases' })).toBeVisible()

    // The password now asks for the second factor, which the passkey gives.
    await page.getByRole('button', { name: 'Sign out' }).click()
    await expect(page).toHaveURL(/\/sign-in$/)
    await signInWithPassword(page, credentials)
    await expect(page.getByRole('heading', { name: 'Confirm it is you' })).toBeVisible()
    await page.getByRole('button', { name: 'Use a passkey' }).click()
    await expect(page).toHaveURL(/\/$/)
    await expect(page.getByRole('heading', { name: 'Bases' })).toBeVisible()

    // Removing the passkey turns two-factor authentication off again.
    await page.getByRole('button', { name: 'Account', exact: true }).click()
    await dialog.getByRole('button', { name: 'Remove Virtual key' }).click()
    await expect(dialog.getByText('No passkeys yet.')).toBeVisible()
  } finally {
    await context.close()
  }
}

async function signInWithPassword(page: Page, credentials: { email: string; password: string }) {
  await page.goto('/sign-in')
  await page.getByLabel('Email address').fill(credentials.email)
  await page.getByLabel('Password').fill(credentials.password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
}
