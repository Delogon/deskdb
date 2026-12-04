import { useCallback, useEffect, useRef } from 'react'
import { setLocale as saveLocale } from './api/generated'
import { type Locale, useI18n } from './i18n'

/**
 * Keeps the server's idea of the person's language in step with the web app.
 * The server writes e-mail (alerts, digests) in that language, so it has to
 * know what was chosen here. Two cases send it: the person picks a language
 * (the returned function), and a signed-in person the server has no language
 * for yet, which sends the one in use. A failed save is not worth a message;
 * the next sign-in tries again.
 */
export function useLocalePreference(serverLocale: string | undefined): (next: Locale) => void {
  const { locale, setLocale } = useI18n()
  const sent = useRef<string | undefined>(undefined)

  const send = useCallback((value: string) => {
    if (sent.current === value) return
    sent.current = value
    saveLocale({ body: { locale: value } }).catch(() => {
      sent.current = undefined
    })
  }, [])

  // serverLocale is undefined while the session is not known, and "" when the
  // person has not chosen a language yet.
  useEffect(() => {
    if (serverLocale === '') send(locale)
    else if (serverLocale !== undefined) sent.current = serverLocale
  }, [serverLocale, locale, send])

  return useCallback(
    (next: Locale) => {
      setLocale(next)
      if (serverLocale !== undefined) send(next)
    },
    [setLocale, send, serverLocale],
  )
}
