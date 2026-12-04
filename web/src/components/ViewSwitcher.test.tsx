import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import type { View } from '../lib/api/queries'
import { I18nProvider } from '../lib/i18n'
import { ViewSwitcher } from './ViewSwitcher'

it('offers publish and revoke only for shared views', async () => {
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
  const publish = vi.fn(async () => {})
  const revoke = vi.fn(async () => {})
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
        onPublishLink={publish}
        onRevokeLink={revoke}
      />
    </I18nProvider>,
  )
  fireEvent.click(screen.getByRole('button', { expanded: false }))
  const [manageShared, managePersonal] = screen.getAllByRole('button', { expanded: false })
  if (!manageShared || !managePersonal) {
    throw new Error('Expected manage buttons for both views')
  }
  fireEvent.click(manageShared)
  fireEvent.click(screen.getByRole('button', { name: 'Publish public link' }))
  await waitFor(() => expect(publish).toHaveBeenCalledWith(shared))
  fireEvent.click(screen.getByRole('button', { name: 'Revoke public link' }))
  await waitFor(() => expect(revoke).toHaveBeenCalledWith(shared))
  fireEvent.click(managePersonal)
  expect(screen.queryByRole('button', { name: 'Publish public link' })).toBeNull()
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
        onPublishLink={noop}
        onRevokeLink={noop}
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
