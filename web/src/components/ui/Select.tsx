import { forwardRef, type SelectHTMLAttributes } from 'react'
import { inputCompact } from './classes'

/** A native select with the shared input look. Native props and the ref pass through. */
export const Select = forwardRef<HTMLSelectElement, SelectHTMLAttributes<HTMLSelectElement>>(
  function Select({ className, ...rest }, ref) {
    return (
      <select
        ref={ref}
        className={className ? `${inputCompact} ${className}` : inputCompact}
        {...rest}
      />
    )
  },
)
