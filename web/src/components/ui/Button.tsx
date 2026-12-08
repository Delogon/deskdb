import { type ButtonHTMLAttributes, forwardRef } from 'react'
import { buttonDanger, buttonIcon, buttonPrimary, buttonQuiet, buttonSecondary } from './classes'

export type ButtonVariant = 'primary' | 'secondary' | 'quiet' | 'icon' | 'danger'

const variantClass: Record<ButtonVariant, string> = {
  primary: buttonPrimary,
  secondary: buttonSecondary,
  quiet: buttonQuiet,
  icon: buttonIcon,
  danger: buttonDanger,
}

export type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & { variant?: ButtonVariant }

/** A button with the shared look. Defaults to `type="button"`; native props and the ref pass through. */
export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { variant = 'primary', className, type = 'button', ...rest },
  ref,
) {
  const classes = className ? `${variantClass[variant]} ${className}` : variantClass[variant]
  return <button ref={ref} type={type} className={classes} {...rest} />
})
