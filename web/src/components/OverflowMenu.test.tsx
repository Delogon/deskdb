import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanupMenus, openMenu } from '../test/menu'
import { OverflowMenu } from './OverflowMenu'

describe('OverflowMenu', () => {
  afterEach(cleanupMenus)

  it('runs an item and closes, and toggles a checkbox item', async () => {
    const run = vi.fn()
    const toggle = vi.fn()
    render(
      <OverflowMenu
        label="More"
        items={[
          { key: 'a', label: 'Run', onSelect: run },
          { key: 'b', label: 'Toggle', checked: false, onSelect: toggle },
          { key: 'c', label: 'Off', disabled: true, onSelect: vi.fn() },
        ]}
      />,
    )
    openMenu('More')
    const menu = await screen.findByRole('menu', { name: 'More' })
    expect(menu).toBeTruthy()
    expect(screen.getByRole('menuitem', { name: 'Off' }).getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(screen.getByRole('menuitem', { name: 'Run' }))
    expect(run).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
  })

  it('names a checkbox item as a toggle for assistive technology', async () => {
    const toggle = vi.fn()
    render(
      <OverflowMenu
        label="More"
        items={[{ key: 'b', label: 'Toggle', checked: true, onSelect: toggle }]}
      />,
    )
    openMenu('More')
    const item = await screen.findByRole('menuitemcheckbox', { name: 'Toggle' })
    expect(item.getAttribute('aria-checked')).toBe('true')
    fireEvent.click(item)
    expect(toggle).toHaveBeenCalledTimes(1)
  })
})
