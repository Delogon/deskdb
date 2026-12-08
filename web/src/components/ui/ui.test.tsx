import { render, screen } from '@testing-library/react'
import { createRef } from 'react'
import { describe, expect, it } from 'vitest'
import { Button, buttonPrimary, Field, Select, TextInput } from './index'

describe('ui primitives', () => {
  it('Button keeps the exact primary class string, defaults to type=button and forwards ref', () => {
    const ref = createRef<HTMLButtonElement>()
    render(
      <Button ref={ref} disabled aria-label="Save">
        Go
      </Button>,
    )
    const b = screen.getByRole('button', { name: 'Save' })
    expect(b.className).toBe(buttonPrimary)
    expect(b).toHaveProperty('type', 'button')
    expect(b).toHaveProperty('disabled', true)
    expect(ref.current).toBe(b)
  })

  it('Button appends a caller class and honours variant', () => {
    render(
      <Button variant="icon" className="extra">
        x
      </Button>,
    )
    expect(screen.getByRole('button').className).toMatch(/h-7 w-7.* extra$/)
  })

  it('Field wires label, hint and error to the control', () => {
    render(
      <Field label="Email" hint="Work address" error="Required">
        <TextInput />
      </Field>,
    )
    const input = screen.getByLabelText('Email')
    expect(input.getAttribute('aria-invalid')).toBe('true')
    const described = input.getAttribute('aria-describedby') ?? ''
    expect(described.split(' ')).toHaveLength(2)
    expect(screen.getByText('Work address').id).toBe(described.split(' ')[0])
    expect(screen.getByRole('alert').textContent).toBe('Required')
  })

  it('Select and TextInput forward refs and native props', () => {
    const r1 = createRef<HTMLInputElement>()
    const r2 = createRef<HTMLSelectElement>()
    render(
      <>
        <TextInput ref={r1} placeholder="p" look="large" />
        <Select ref={r2} aria-label="s">
          <option>a</option>
        </Select>
      </>,
    )
    expect(r1.current?.placeholder).toBe('p')
    expect(r2.current).toBe(screen.getByLabelText('s'))
  })
})
