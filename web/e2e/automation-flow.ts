import { createHmac } from 'node:crypto'
import { createServer, type IncomingMessage } from 'node:http'
import { type Browser, expect, type Page } from '@playwright/test'
import { type Credentials, createTeamBase, signInWithPassword } from './team-flow'

interface Received {
  path: string
  headers: IncomingMessage['headers']
  body: string
}

/**
 * A receiver on the loopback address, which scripts/e2e.sh allows the
 * outbound guard to reach (DESKDB_OUTBOUND_ALLOWED_NETWORKS). It is not the
 * server's own host (localhost), which the guard always refuses.
 *
 * - /hook answers 500 to the first attempt of every webhook delivery and 200
 *   to the retry, and remembers every request.
 * - /call answers 200 and /fail answers 500.
 */
async function startReceiver() {
  const port = Number(process.env.E2E_RECEIVER_PORT ?? 8099)
  const received: Received[] = []
  const seen = new Set<string>()
  const server = createServer((request, response) => {
    const chunks: Buffer[] = []
    request.on('data', (chunk: Buffer) => chunks.push(chunk))
    request.on('end', () => {
      const path = request.url ?? ''
      received.push({ path, headers: request.headers, body: Buffer.concat(chunks).toString() })
      let status = 200
      if (path === '/fail') status = 500
      if (path === '/hook') {
        const delivery = String(request.headers['deskdb-delivery'] ?? '')
        status = seen.has(delivery) ? 200 : 500
        seen.add(delivery)
      }
      response.writeHead(status, { 'Content-Type': 'text/plain' })
      response.end(status === 200 ? 'ok' : 'try again')
    })
  })
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(port, '127.0.0.1', resolve)
  })
  return {
    origin: `http://127.0.0.1:${port}`,
    received,
    close: () => new Promise<void>((resolve) => server.close(() => resolve())),
  }
}

async function addRecord(page: Page, tableId: string, values: Record<string, unknown>) {
  const res = await page.request.post(`/api/v1/tables/${tableId}/records`, {
    data: { records: [{ values }] },
  })
  expect(res.ok()).toBe(true)
  return ((await res.json()) as { id: string }[])[0]?.id ?? ''
}

/**
 * Release check of an automation and a webhook (issue #56): a record trigger
 * with a condition, a record action, an email action and a URL action through
 * the outbound guard, the run history, a failure alert after three failed
 * runs, and a webhook delivery that is retried after the receiver failed it.
 *
 * No SMTP server is configured in the end-to-end setup, so the email step is
 * checked in the run history, as one email handed to the mailer.
 */
export async function verifyAutomationFlow(browser: Browser, adminCredentials: Credentials) {
  const receiver = await startReceiver()
  const context = await browser.newContext({ locale: 'en-US' })
  context.setDefaultTimeout(15_000)
  try {
    const page = await context.newPage()
    await signInWithPassword(page, adminCredentials)
    const team = await createTeamBase(page, 'Automation release base')

    const table = await page.request.get(`/api/v1/tables/${team.tableId}`)
    const fields = ((await table.json()) as { fields: { id: string; name: string }[] }).fields
    const field = (name: string) => {
      const found = fields.find((f) => f.name === name)
      if (!found) throw new Error(`Expected the field ${name}`)
      return found.id
    }
    const nameId = field('Name')
    const notesId = field('Notes')

    // The webhook: every new record in the table, to the receiver.
    const created = await page.request.post(`/api/v1/bases/${team.baseId}/webhooks`, {
      data: {
        name: 'Release hook',
        url: `${receiver.origin}/hook`,
        events: ['record.created'],
        tableId: team.tableId,
        enabled: true,
      },
    })
    expect(created.ok(), await created.text()).toBe(true)
    const { webhook, secret } = (await created.json()) as {
      webhook: { id: string }
      secret: string
    }

    // Calls the outbound guard refuses are refused when the automation is
    // saved: the server's own host, and a port below 1024 other than 80 and 443.
    for (const url of [
      `${new URL(page.url()).origin}/api/v1/auth/session`,
      `${receiver.origin.replace(/:\d+$/, '')}:22/`,
    ]) {
      const refused = await page.request.post(`/api/v1/bases/${team.baseId}/automations`, {
        data: {
          name: 'Refused call',
          trigger: { type: 'record.created', tableId: team.tableId },
          actions: [{ type: 'url.call', method: 'GET', url }],
        },
      })
      expect(refused.status(), url).toBe(422)
    }

    // Record trigger, condition, record action, email action, URL action.
    const escalate = await page.request.post(`/api/v1/bases/${team.baseId}/automations`, {
      data: {
        name: 'Escalate urgent orders',
        enabled: true,
        trigger: { type: 'record.created', tableId: team.tableId },
        conditions: { operator: 'eq', fieldId: nameId, value: 'Urgent order' },
        actions: [
          {
            type: 'record.update',
            tableId: team.tableId,
            recordId: { ref: 'trigger.record.id' },
            values: { [notesId]: { value: 'Escalated' } },
          },
          {
            type: 'email.send',
            to: [{ value: 'ops@example.org' }],
            subject: { template: `Urgent: {{trigger.record.values.${nameId}}}` },
            body: { template: 'Please look at it.' },
          },
          {
            type: 'url.call',
            method: 'POST',
            url: `${receiver.origin}/call`,
            body: { template: '{"record": "{{trigger.record.id}}"}' },
          },
        ],
      },
    })
    expect(escalate.ok(), await escalate.text()).toBe(true)
    const escalateId = ((await escalate.json()) as { id: string }).id

    // A second automation whose call always fails.
    const failing = await page.request.post(`/api/v1/bases/${team.baseId}/automations`, {
      data: {
        name: 'Always failing call',
        enabled: true,
        trigger: { type: 'record.created', tableId: team.tableId },
        conditions: { operator: 'eq', fieldId: nameId, value: 'Failing order' },
        actions: [{ type: 'url.call', method: 'GET', url: `${receiver.origin}/fail` }],
      },
    })
    expect(failing.ok(), await failing.text()).toBe(true)
    const failingId = ((await failing.json()) as { id: string }).id

    // One record that meets the condition, one that does not, and three that fail.
    const urgentId = await addRecord(page, team.tableId, { [nameId]: 'Urgent order' })
    await addRecord(page, team.tableId, { [nameId]: 'Routine order' })
    for (let i = 0; i < 3; i++) await addRecord(page, team.tableId, { [nameId]: 'Failing order' })

    // The run history, in the builder: a succeeded run with its three steps,
    // and skipped runs for the records that did not meet the condition.
    await page.goto(`/bases/${team.baseId}?automation=${escalateId}`)
    const dialog = page.getByRole('dialog', { name: 'Automations' })
    await expect(dialog).toBeVisible()
    await dialog.getByRole('button', { name: 'Run history' }).click()
    const runs = dialog.getByRole('listitem')
    await expect(async () => {
      await expect(runs.filter({ hasText: 'Succeeded' })).toHaveCount(1)
      // The other four records do not meet the condition.
      await expect(runs.filter({ hasText: 'Skipped' })).toHaveCount(4)
    }).toPass({ timeout: 30_000 })
    await runs.filter({ hasText: 'Succeeded' }).getByRole('button').click()
    await expect(dialog.getByText('Step 1: Update a record')).toBeVisible()
    await expect(dialog.getByText('Step 2: Send an email')).toBeVisible()
    await expect(dialog.getByText('Step 3: Call a URL')).toBeVisible()

    const history = await page.request.get(`/api/v1/automations/${escalateId}/runs`)
    const escalateRuns = (
      (await history.json()) as {
        runs: { status: string; steps: { type: string; status: string; output?: unknown }[] }[]
      }
    ).runs
    const done = escalateRuns.find((r) => r.status === 'succeeded')
    expect(done?.steps.map((s) => `${s.type}:${s.status}`)).toEqual([
      'record.update:succeeded',
      'email.send:succeeded',
      'url.call:succeeded',
    ])
    // No SMTP server: the step hands one email to the mailer, which records
    // it as skipped instead of delivering it.
    expect(done?.steps[1]?.output).toEqual({ sent: 1 })

    // The record action changed the record, and the URL action reached the receiver.
    const record = await page.request.get(`/api/v1/tables/${team.tableId}/records/${urgentId}`)
    expect(JSON.stringify(await record.json())).toContain('Escalated')
    const call = receiver.received.find((r) => r.path === '/call')
    expect(call && JSON.parse(call.body)).toEqual({ record: urgentId })

    // Three failed runs in a row alert the owner, once.
    await expect(async () => {
      const failed = await page.request.get(`/api/v1/automations/${failingId}/runs`)
      const list = ((await failed.json()) as { runs: { status: string }[] }).runs
      expect(list.filter((r) => r.status === 'failed')).toHaveLength(3)
    }).toPass({ timeout: 30_000 })
    await page.goto('/')
    await page.getByRole('button', { name: /^Notifications/ }).click()
    const inbox = page.getByRole('dialog', { name: 'Notifications' })
    await expect(inbox.getByText('An automation failed')).toBeVisible()
    await expect(inbox.getByText('Always failing call').first()).toBeVisible()

    // The webhook: the receiver failed the first attempt, so the delivery
    // waits and is retried (the first retry comes after 30 seconds).
    await expect(async () => {
      const deliveries = await page.request.get(`/api/v1/webhooks/${webhook.id}/deliveries`)
      const items = (
        (await deliveries.json()) as {
          items: { status: string; attempts: number }[]
        }
      ).items
      expect(items.length).toBeGreaterThanOrEqual(5)
      expect(items.every((d) => d.status === 'delivered' && d.attempts === 2)).toBe(true)
    }).toPass({ timeout: 100_000 })

    const hooks = receiver.received.filter((r) => r.path === '/hook')
    const first = hooks[0]
    if (!first) throw new Error('Expected the receiver to be called')
    const sameDelivery = hooks.filter(
      (r) => r.headers['deskdb-delivery'] === first.headers['deskdb-delivery'],
    )
    expect(sameDelivery).toHaveLength(2)
    expect(first.headers['idempotency-key']).toBe(first.headers['deskdb-delivery'])
    expect(first.headers['deskdb-event']).toBe('record.created')
    for (const attempt of sameDelivery) {
      const signature = createHmac('sha256', secret)
        .update(`${attempt.headers['deskdb-timestamp']}.${attempt.body}`)
        .digest('hex')
      expect(String(attempt.headers['deskdb-signature'])).toContain(`v1=${signature}`)
    }

    // The log in the app shows the delivery with both attempts.
    await page.goto(`/bases/${team.baseId}`)
    await page.getByRole('button', { name: 'More base actions' }).click()
    await page.getByRole('menuitem', { name: 'Webhooks', exact: true }).click()
    const hookDialog = page.getByRole('dialog', { name: 'Webhooks' })
    await hookDialog.getByRole('button', { name: 'Deliveries of Release hook' }).click()
    await expect(hookDialog.getByText('2 attempts').first()).toBeVisible()
    await expect(hookDialog.getByText('Delivered').first()).toBeVisible()
  } finally {
    await context.close()
    await receiver.close()
  }
}
