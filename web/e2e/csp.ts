import type { Browser, BrowserContext } from '@playwright/test'

const sinks = new WeakMap<Browser, { current: string[] }>()

/**
 * Collects every Content-Security-Policy violation that any page or frame of
 * the browser's contexts reports from now on. The core flows assert that the
 * list stays empty, so a style attribute, an injected <style> element or an
 * inline script that the policy blocks fails the run, not just the console.
 *
 * Embedding denied on purpose (frame-ancestors) is not a violation of the
 * page that is being tested, so it is left out.
 */
export function watchCspViolations(browser: Browser): string[] {
  // The browser is shared by the tests of a worker. It is patched once; each
  // call starts a new list for the contexts created from then on.
  const violations: string[] = []
  const known = sinks.get(browser)
  if (known) {
    known.current = violations
    return violations
  }
  const sink = { current: violations }
  sinks.set(browser, sink)
  const original = browser.newContext.bind(browser)
  const watched = async (...args: Parameters<Browser['newContext']>): Promise<BrowserContext> => {
    const context = await original(...args)
    await context.exposeFunction('__deskdbCspViolation', (description: string) => {
      sink.current.push(description)
    })
    await context.addInitScript(() => {
      document.addEventListener(
        'securitypolicyviolation',
        (event) => {
          if (event.violatedDirective.startsWith('frame-ancestors')) return
          const report = (
            window as unknown as { __deskdbCspViolation?: (description: string) => void }
          ).__deskdbCspViolation
          report?.(
            `${event.violatedDirective} blocked ${event.blockedURI || 'inline'} on ${event.documentURI}: ${event.sample}`,
          )
        },
        true,
      )
    })
    return context
  }
  browser.newContext = watched as Browser['newContext']
  return violations
}
