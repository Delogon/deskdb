// Public links of a view: a link that shows the view read-only, or, for a form view, the form.
import { useMutation } from '@tanstack/react-query'
import { unwrap, unwrapEmpty } from './errors'
import { publishForm, publishViewLink, revokeForm, revokeViewLink } from './generated'

/** What publishing asks for: the form's options, or the public link's. */
export type PublishLinkInput =
  | { kind: 'form'; viewId: string; requireSignIn: boolean; responseCap?: number }
  | { kind: 'link'; viewId: string; password: string; embedOrigins: string[] }

/** Publishes a link, replacing any earlier one. The answer is the full address to share. */
export function usePublishViewLink() {
  return useMutation({
    mutationFn: async (input: PublishLinkInput): Promise<string> => {
      const { path } =
        input.kind === 'form'
          ? await unwrap(
              publishForm({
                path: { viewId: input.viewId },
                body: { requireSignIn: input.requireSignIn, responseCap: input.responseCap },
              }),
            )
          : await unwrap(
              publishViewLink({
                path: { viewId: input.viewId },
                body: { password: input.password, embedOrigins: input.embedOrigins },
              }),
            )
      return new URL(path, window.location.origin).href
    },
  })
}

/** Revokes the published link of a view, or of its form. */
export function useRevokeViewLink() {
  return useMutation({
    mutationFn: async (input: { viewId: string; form: boolean }) => {
      const path = { viewId: input.viewId }
      await unwrapEmpty(input.form ? revokeForm({ path }) : revokeViewLink({ path }))
    },
  })
}
