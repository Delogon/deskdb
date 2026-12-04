import { expect, test } from '@playwright/test'
import { watchCspViolations } from './csp'

// The app's policy has no 'unsafe-inline' for scripts or styles. React's style
// prop and the libraries we use set styles through the CSSOM
// (element.style.x = ...), which the policy allows; only style attributes in
// markup and <style> elements are blocked. These tests pin both halves, so a
// change that starts to rely on inline markup styles fails here first.

test.describe('Content Security Policy', () => {
  test('the app page allows CSSOM styles and blocks inline markup styles', async ({ browser }) => {
    const violations = watchCspViolations(browser)
    const context = await browser.newContext()
    const page = await context.newPage()
    const response = await page.goto('/')
    const policy = response?.headers()['content-security-policy'] ?? ''
    expect(policy).toContain("style-src 'self';")
    expect(policy).toContain("script-src 'self';")
    expect(policy).not.toContain('unsafe-inline')
    expect(policy).toContain('report-uri /csp-report')

    // CSSOM styles, as React's style prop and Floating UI, Virtual and Tiptap set them.
    const applied = await page.evaluate(() => {
      const el = document.createElement('div')
      document.body.append(el)
      el.style.color = 'rgb(255, 0, 0)'
      el.style.setProperty('--accent', '#123456')
      return getComputedStyle(el).color
    })
    expect(applied).toBe('rgb(255, 0, 0)')
    expect(violations).toEqual([])

    // The control: markup styles are refused, and the listener sees it.
    await page.evaluate(() => {
      const el = document.createElement('div')
      el.setAttribute('style', 'color: blue')
      document.body.append(el)
      const style = document.createElement('style')
      style.textContent = 'body { color: green }'
      document.head.append(style)
    })
    await expect.poll(() => violations.length).toBeGreaterThanOrEqual(1)
    expect(violations.join('\n')).toMatch(/style-src/)
    await context.close()
  })

  test('the API reference keeps the documented exception, for styles only', async ({ page }) => {
    const response = await page.goto('/reference')
    const policy = response?.headers()['content-security-policy'] ?? ''
    expect(policy).toContain("style-src 'self' 'unsafe-inline'")
    expect(policy).toContain("script-src 'self';")
    expect(policy).toContain("connect-src 'self';")
  })

  test('the report endpoint takes a violation report and rate limits a flood', async ({
    request,
  }) => {
    const report = {
      'csp-report': { 'document-uri': 'http://localhost/', 'violated-directive': 'style-src-attr' },
    }
    const first = await request.post('/csp-report', {
      data: JSON.stringify(report),
      headers: { 'Content-Type': 'application/csp-report' },
    })
    expect(first.status()).toBe(204)
    let limited = false
    for (let i = 0; i < 60 && !limited; i++) {
      const response = await request.post('/csp-report', {
        data: JSON.stringify(report),
        headers: { 'Content-Type': 'application/csp-report' },
      })
      limited = response.status() === 429
    }
    expect(limited).toBe(true)
  })
})
