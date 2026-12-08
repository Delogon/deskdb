/**
 * The DeskDB mark: three table rows that together form a D. It draws in
 * currentColor, so the caller picks the colour.
 */
export function LogoMark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 64 64" aria-hidden="true" focusable="false" className={className}>
      <path
        fill="currentColor"
        d="M10 6h20A26 26 0 0 1 52.52 19H10zM10 25.5h45.17a26 26 0 0 1 0 13H10zM10 45h42.52A26 26 0 0 1 30 58H10z"
      />
    </svg>
  )
}
