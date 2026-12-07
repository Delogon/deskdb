import type { View } from '../../lib/api/queries'

// Publishing a view as a public link or a public form, and taking it back.
// The server keeps one link a view: publishing again replaces the old one.

export async function publishViewLink(view: View, notify: (message: string) => void) {
  if (!window.confirm('Publishing replaces any existing public link. Continue?')) return
  if (view.kind === 'form') {
    const requireSignIn = window.confirm(
      'Require respondents to sign in? Select Cancel to allow anonymous submissions.',
    )
    const cap = window.prompt('Maximum responses (leave empty for no limit):')
    if (cap === null) return
    const responseCap = cap.trim() ? Number(cap) : undefined
    if (responseCap !== undefined && (!Number.isInteger(responseCap) || responseCap < 1))
      throw new Error('Enter a positive response limit.')
    const response = await fetch(`/api/v1/views/${view.id}/form-link`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ requireSignIn, responseCap }),
    })
    if (!response.ok) throw new Error('Could not publish the form.')
    const result = (await response.json()) as { path: string }
    const link = new URL(result.path, window.location.origin).href
    try {
      await navigator.clipboard.writeText(link)
      notify('Form link copied. Any previous form link has been revoked.')
    } catch {
      window.prompt('Copy the form link:', link)
    }
    return
  }
  const password = window.prompt('Optional password for the public link (leave empty for none):')
  if (password === null) return
  const origins = window.prompt(
    'Allowed embed origins, separated by commas (leave empty to disable embedding):',
  )
  if (origins === null) return
  const response = await fetch(`/api/v1/views/${view.id}/link`, {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      password,
      embedOrigins: origins
        .split(',')
        .map((origin) => origin.trim())
        .filter(Boolean),
    }),
  })
  if (!response.ok) throw new Error('Could not publish the public link.')
  const result = (await response.json()) as { path: string }
  const link = new URL(result.path, window.location.origin).href
  try {
    await navigator.clipboard.writeText(link)
    notify('Public link copied. Any previous public link has been revoked.')
  } catch {
    window.prompt('Copy the public link:', link)
  }
}

export async function revokeViewLink(view: View, notify: (message: string) => void) {
  if (!window.confirm('Revoke the public link for this view?')) return
  const response = await fetch(
    `/api/v1/views/${view.id}/${view.kind === 'form' ? 'form-link' : 'link'}`,
    { method: 'DELETE', credentials: 'same-origin' },
  )
  if (!response.ok) throw new Error('Could not revoke the public link.')
  notify('Public link revoked.')
}
