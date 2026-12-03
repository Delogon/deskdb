// Lightweight, zero-dependency field-type icons for @deskdb/grid headers.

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
    case 'attachment':
      content = (
        <path d="M6 9.5 10 5.5a1.5 1.5 0 0 1 2.1 2.1l-5.2 5.2a2.8 2.8 0 0 1-4-4l6-6a4 4 0 0 1 5.7 5.7l-4.9 4.9" />
      )
      break
    case 'link':
      content = (
        <>
          <rect x="2.5" y="6.5" width="5" height="7" rx="1.5" />
          <path d="M8.5 4.5h4a1 1 0 0 1 1 1v6M11 9.5l2.5-2.5L11 4.5" />
        </>
      )
      break
    case 'phone':
      content = (
        <path d="M13.5 10.8v1.8a1.2 1.2 0 0 1-1.31 1.2 11.8 11.8 0 0 1-5.15-1.83 11.6 11.6 0 0 1-3.58-3.58A11.8 11.8 0 0 1 1.63 3.24 1.2 1.2 0 0 1 2.82 1.93h1.8a1.2 1.2 0 0 1 1.2 1.03 7.6 7.6 0 0 0 .42 1.68 1.2 1.2 0 0 1-.27 1.26l-.76.76a9.6 9.6 0 0 0 3.58 3.58l.76-.76a1.2 1.2 0 0 1 1.26-.27 7.6 7.6 0 0 0 1.68.42 1.2 1.2 0 0 1 1.01 1.17Z" />
      )
      break
    case 'rating':
      content = (
        <path d="M8 2.1l1.82 3.69 4.08.59-2.95 2.88.7 4.06L8 11.4l-3.65 1.92.7-4.06L2.1 6.38l4.08-.59L8 2.1Z" />
      )
      break
    case 'collaborator':
      content = (
        <>
          <circle cx="8" cy="5.25" r="2.5" />
          <path d="M3 13.5a5 5 0 0 1 10 0" />
        </>
      )
      break
    case 'createdBy':
      content = (
        <>
          <circle cx="6" cy="5" r="2.25" />
          <path d="M2 13.5a4 4 0 0 1 8 0M10.75 8.25 12 9.5l2.5-2.75" />
        </>
      )
      break
    case 'lastModifiedBy':
      content = (
        <>
          <circle cx="6" cy="5" r="2.25" />
          <path d="M2 13.5a4 4 0 0 1 6.75-2.9M12 10v1.25l.9.55" />
          <circle cx="12" cy="11.25" r="2.5" />
        </>
      )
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
