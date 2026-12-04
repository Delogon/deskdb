import { expect, test } from '@playwright/test'
import { verifyAutomationFlow } from './automation-flow'
import { watchCspViolations } from './csp'
import { verifyTeamFlow } from './team-flow'

// Release checks of issue #56. They run after the smoke flow, which performs
// the first-run setup, and sign in as the administrator it created.
const ADMIN = { email: 'ada@example.org', password: 'correct horse battery staple' }

test.describe
  .serial('M3 release checks', () => {
    test.describe.configure({ retries: 0 })

    test('team flow: invite, single sign-on with a second factor, mention, inbox, history and audit log', async ({
      browser,
    }) => {
      test.setTimeout(180_000)
      const cspViolations = watchCspViolations(browser)
      await verifyTeamFlow(browser, ADMIN)
      expect(cspViolations, cspViolations.join('\n')).toEqual([])
    })

    test('automation and webhook: trigger, condition, record, email and URL actions, run history, failure alert and a retried delivery', async ({
      browser,
    }) => {
      test.setTimeout(240_000)
      const cspViolations = watchCspViolations(browser)
      await verifyAutomationFlow(browser, ADMIN)
      expect(cspViolations, cspViolations.join('\n')).toEqual([])
    })
  })
