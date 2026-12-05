// M5-S11: the server refuses a password on the block list of common passwords,
// or found in a known breach, with a problem type. The words come from the
// catalogue, so they are in the language of the page.

import { ApiError } from './api/errors'
import type { Messages } from './i18n'

/** The refusal of a password in the person's language, or null when the error is about something else. */
export function passwordProblem(error: unknown, t: Messages): string | null {
  if (!(error instanceof ApiError)) return null
  if (error.type === 'urn:deskdb:problem:common-password') return t.passwordCommon
  if (error.type === 'urn:deskdb:problem:breached-password') return t.passwordBreached
  return null
}
