import { cleanup, fireEvent, screen } from '@testing-library/react'

/** Opens a menu button the way a pointer does; base-ui opens on press, not on click. */
export function openMenu(name: string | RegExp, index = 0) {
  const button = screen.getAllByRole('button', { name })[index] as HTMLElement
  fireEvent.pointerDown(button, { button: 0 })
  fireEvent.mouseDown(button, { button: 0 })
  fireEvent.pointerUp(button, { button: 0 })
  fireEvent.mouseUp(button, { button: 0 })
  fireEvent.click(button)
  return button
}

/**
 * Removes what an open menu left behind. A menu is portalled to the body, and
 * one still open when a test ends would be found by the next test.
 */
export function cleanupMenus() {
  cleanup()
  document.body.replaceChildren()
}
