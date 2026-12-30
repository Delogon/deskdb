import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it } from 'vitest'
import { useKeptFocus } from './useKeptFocus'

function List() {
  const keep = useKeptFocus()
  const [items, setItems] = useState(['one', 'two', 'three'])
  return (
    <div ref={keep} tabIndex={-1} data-testid="part">
      <ul>
        {items.map((item) => (
          <li key={item}>
            {item}
            <button type="button" onClick={() => setItems(items.filter((i) => i !== item))}>
              Hide {item}
            </button>
          </li>
        ))}
      </ul>
    </div>
  )
}

const press = (name: string) => {
  const button = screen.getByRole('button', { name })
  button.focus()
  fireEvent.click(button)
}

describe('useKeptFocus', () => {
  it('goes to the next item, then to the last one, then to the part', async () => {
    render(<List />)
    press('Hide two')
    await waitFor(() => expect(document.activeElement?.textContent).toBe('threeHide three'))
    press('Hide three')
    await waitFor(() => expect(document.activeElement?.textContent).toBe('oneHide one'))
    press('Hide one')
    await waitFor(() => expect(document.activeElement).toBe(screen.getByTestId('part')))
  })

  it('leaves the focus alone after a press elsewhere', async () => {
    render(<List />)
    const button = screen.getByRole('button', { name: 'Hide one' })
    button.focus()
    button.blur()
    fireEvent.pointerDown(document.body)
    fireEvent.click(button)
    await new Promise((done) => setTimeout(done, 0))
    expect(document.activeElement).toBe(document.body)
  })
})
