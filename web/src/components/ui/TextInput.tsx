import { forwardRef, type InputHTMLAttributes } from 'react'
import { inputCompact, inputLarge } from './classes'

export type TextInputProps = InputHTMLAttributes<HTMLInputElement> & { look?: 'compact' | 'large' }

/** A text input with the shared look. Native props and the ref pass through. */
export const TextInput = forwardRef<HTMLInputElement, TextInputProps>(function TextInput(
  { look = 'compact', className, ...rest },
  ref,
) {
  const base = look === 'large' ? inputLarge : inputCompact
  return <input ref={ref} className={className ? `${base} ${className}` : base} {...rest} />
})
