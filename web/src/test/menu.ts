import { cleanup, fireEvent, screen } from '@testing-library/react'

/** Opens a menu button with a click. */
export function openMenu(name: string | RegExp, index = 0) {
  const button = screen.getAllByRole('button', { name })[index] as HTMLElement
  fireEvent.click(button)
  return button
}

/** Removes what an open menu left behind; menus are portalled to the body. */
export function cleanupMenus() {
  cleanup()
  document.body.replaceChildren()
}
