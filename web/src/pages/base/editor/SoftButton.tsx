import { forwardRef } from 'react'
import { Button, type ButtonProps } from '../../../components/ui'

const off =
  'aria-disabled:cursor-default aria-disabled:opacity-50 aria-disabled:hover:opacity-50 aria-disabled:hover:bg-transparent'

/**
 * A button that is switched off without losing the focus: a disabled element
 * drops it to the page. It says that it is off and does nothing.
 */
export const SoftButton = forwardRef<HTMLButtonElement, ButtonProps & { off?: boolean }>(
  function SoftButton({ off: isOff, onClick, className = '', variant, ...rest }, ref) {
    // The accent background of the primary button stays when it is off.
    const keep = !variant || variant === 'primary' ? '!bg-[var(--db-accent)]' : ''
    return (
      <Button
        ref={ref}
        variant={variant}
        aria-disabled={isOff || undefined}
        className={`${className} ${off} ${isOff ? keep : ''}`}
        onClick={isOff ? undefined : onClick}
        {...rest}
      />
    )
  },
)
