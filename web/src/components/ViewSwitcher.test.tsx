import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeAll, expect, it, vi } from 'vitest'
import type { View } from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { ViewSwitcher } from './ViewSwitcher'

const sdk = vi.hoisted(() => ({
  publishViewLink: vi.fn(),
  publishForm: vi.fn(),
  revokeViewLink: vi.fn(),
  revokeForm: vi.fn(),
}))
vi.mock('../lib/api/generated', async (original) => ({
  ...(await original<typeof import('../lib/api/generated')>()),
  ...sdk,
}))

beforeAll(() => {
  HTMLDialogElement.prototype.showModal = function showModal() {
    this.setAttribute('open', '')
  }
  HTMLDialogElement.prototype.close = function close() {
    this.removeAttribute('open')
  }
})

const sharedView: View = {
  id: 'shared',
  tableId: 'table',
  name: 'Shared',
  kind: 'grid',
  personal: false,
  locked: false,
  config: {},
}

function renderSwitcher(views: View[]) {
  const noop = vi.fn(async () => {})
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nProvider>
        <ViewSwitcher
          views={views}
          selected={views[0]}
          pending={false}
          onSelect={() => {}}
          onCreate={noop}
          onRename={noop}
          onDuplicate={noop}
          onMove={noop}
          onTrash={noop}
          onLock={noop}
          onShare={noop}
        />
      </I18nProvider>
    </QueryClientProvider>,
  )
  fireEvent.click(screen.getByRole('button', { expanded: false }))
  const [manage] = screen.getAllByRole('button', { expanded: false })
  if (!manage) throw new Error('Expected a manage button')
  fireEvent.click(manage)
}

const ok = (data?: unknown) => ({
  data,
  response: { ok: true, status: data ? 200 : 204 },
  request: { method: 'POST' },
})

it('offers publish and revoke only for shared views', () => {
  const personal: View = { ...sharedView, id: 'personal', name: 'Personal', personal: true }
  renderSwitcher([sharedView, personal])
  expect(screen.getByRole('button', { name: 'Publish public link' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Revoke public link' })).toBeTruthy()
  const managePersonal = screen.getAllByRole('button', { expanded: false })[0]
  if (!managePersonal) throw new Error('Expected a manage button for the personal view')
  fireEvent.click(managePersonal)
  expect(screen.queryByRole('button', { name: 'Publish public link' })).toBeNull()
})

it('publishes a public link from the dialog and shows the address', async () => {
  sdk.publishViewLink.mockResolvedValue(ok({ path: '/p/token' }))
  renderSwitcher([sharedView])
  fireEvent.click(screen.getByRole('button', { name: 'Publish public link' }))
  fireEvent.change(await screen.findByLabelText('Optional password for the public link'), {
    target: { value: 'secret' },
  })
  fireEvent.change(screen.getByLabelText(/Allowed embed origins/), {
    target: { value: 'https://a.example, https://b.example ' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Publish' }))
  await waitFor(() =>
    expect(sdk.publishViewLink).toHaveBeenCalledWith({
      path: { viewId: 'shared' },
      body: { password: 'secret', embedOrigins: ['https://a.example', 'https://b.example'] },
    }),
  )
  const address = (await screen.findByLabelText('Link')) as HTMLInputElement
  expect(address.value).toBe(`${window.location.origin}/p/token`)
})

it('publishes a form link with its options and refuses a bad response limit', async () => {
  sdk.publishForm.mockResolvedValue(ok({ path: '/f/token' }))
  renderSwitcher([{ ...sharedView, kind: 'form' }])
  fireEvent.click(screen.getByRole('button', { name: 'Publish public link' }))
  fireEvent.click(await screen.findByLabelText('Require respondents to sign in'))
  fireEvent.change(screen.getByLabelText(/Maximum responses/), { target: { value: '0' } })
  fireEvent.click(screen.getByRole('button', { name: 'Publish' }))
  expect((await screen.findByRole('alert')).textContent).toBe('Enter a positive response limit.')
  expect(sdk.publishForm).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText(/Maximum responses/), { target: { value: '25' } })
  fireEvent.click(screen.getByRole('button', { name: 'Publish' }))
  await waitFor(() =>
    expect(sdk.publishForm).toHaveBeenCalledWith({
      path: { viewId: 'shared' },
      body: { requireSignIn: true, responseCap: 25 },
    }),
  )
})

it('revokes after a confirmation in the dialog, not the browser', async () => {
  sdk.revokeViewLink.mockResolvedValue(ok())
  renderSwitcher([sharedView])
  fireEvent.click(screen.getByRole('button', { name: 'Revoke public link' }))
  expect(await screen.findByText('Revoke the public link for this view?')).toBeTruthy()
  expect(sdk.revokeViewLink).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Revoke' }))
  await waitFor(() =>
    expect(sdk.revokeViewLink).toHaveBeenCalledWith({ path: { viewId: 'shared' } }),
  )
})

it('lets a member who may not change shared views manage only their own', async () => {
  const shared: View = {
    id: 'shared',
    tableId: 'table',
    name: 'Shared',
    kind: 'grid',
    personal: false,
    locked: false,
    config: {},
  }
  const personal: View = { ...shared, id: 'personal', name: 'Personal', personal: true }
  const noop = vi.fn(async () => {})
  render(
    <I18nProvider>
      <ViewSwitcher
        views={[shared, personal]}
        selected={shared}
        pending={false}
        onSelect={() => {}}
        onCreate={noop}
        onRename={noop}
        onDuplicate={noop}
        onMove={noop}
        onTrash={noop}
        onLock={noop}
        onShare={noop}
        canEditShared={false}
        canShare={false}
      />
    </I18nProvider>,
  )
  fireEvent.click(screen.getByRole('button', { expanded: false }))
  const [manageShared, managePersonal] = screen.getAllByRole('button', { expanded: false })
  if (!manageShared || !managePersonal) {
    throw new Error('Expected manage buttons for both views')
  }
  fireEvent.click(manageShared)
  expect(screen.queryByRole('button', { name: 'Rename view' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Publish public link' })).toBeNull()
  fireEvent.click(managePersonal)
  expect(screen.getByRole('button', { name: 'Rename view' })).toBeTruthy()
})
