// Lightweight, zero-dependency field-type icons for @datenbank/grid headers.

export function FieldTypeIcon({ type }: { type: string }) {
  const iconClass = 'h-3.5 w-3.5 shrink-0 text-[var(--db-text-muted)]'

  let content: React.ReactNode
  switch (type) {
    case 'number':
      content = <path d="M6 2.5 4.5 13.5M11.5 2.5 10 13.5M2.5 6h11M2 10h11" />
      break
    case 'autoNumber':
      content = <path d="M3.5 5.5 5.5 3.5v9M3.5 12.5h4M9.5 6.5h4M9.5 10h4M11.5 4.5v7.5" />
      break
    case 'checkbox':
      content = (
        <>
          <rect x="2.5" y="2.5" width="11" height="11" rx="2.5" />
          <path d="M5.2 8.2 7.2 10.2 10.8 6" />
        </>
      )
      break
    case 'singleSelect':
      content = (
        <>
          <circle cx="8" cy="8" r="5.5" />
          <path d="M5.75 7.25 8 9.5l2.25-2.25" />
        </>
      )
      break
    case 'multiSelect':
      content = (
        <>
          <rect x="2" y="3.5" width="12" height="3.5" rx="1.75" />
          <rect x="2" y="9" width="9" height="3.5" rx="1.75" />
        </>
      )
      break
    case 'date':
    case 'dateTime':
      content = (
        <>
          <rect x="2.25" y="3.25" width="11.5" height="10.5" rx="2" />
          <path d="M5.25 2v2.5M10.75 2v2.5M2.25 6.75h11.5" />
        </>
      )
      break
    case 'createdTime':
    case 'lastModifiedTime':
      content = (
        <>
          <circle cx="8" cy="8" r="5.75" />
          <path d="M8 4.75V8l2.25 1.5" />
        </>
      )
      break
    case 'email':
      content = (
        <>
          <rect x="2" y="3.25" width="12" height="9.5" rx="1.75" />
          <path d="m2.75 4.25 5.25 4 5.25-4" />
        </>
      )
      break
    case 'url':
      content = (
        <path d="M6.5 9.5 9.5 6.5M5 7.5 3.75 8.75a2.5 2.5 0 0 0 3.5 3.5L8.5 11M11 8.5l1.25-1.25a2.5 2.5 0 0 0-3.5-3.5L7.5 5" />
      )
      break
    case 'longText':
      content = <path d="M2.5 4h11M2.5 7.25h11M2.5 10.5h7.5M2.5 13h5" />
      break
    default:
      content = <path d="M3.5 12.75 8 3.25l4.5 9.5M5 9.75h6" />
      break
  }

  return (
    <svg
      width={14}
      height={14}
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.4}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={iconClass}
    >
      {content}
    </svg>
  )
}
