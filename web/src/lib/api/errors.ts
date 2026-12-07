// What goes wrong when a request does, in one shape, and in words.
import { noteReadOnly, noteWritable, READ_ONLY_PROBLEM } from '../readOnly'
import type { ErrorModel } from './generated/types.gen'

/** A field the server rejected, with what is wrong with it. */
/** The message of an error that carried no text of its own. */
export const GENERIC_ERROR = 'The request could not be carried out.'

export interface Problem {
  field: string
  message: string
}

/** A request the server refused, or could not answer. */
export class ApiError extends Error {
  readonly status: number
  readonly problems: readonly Problem[]
  /** Identifies the request in the server's log. */
  readonly requestId: string
  /** The problem type, for a refusal the app can act on, such as `urn:deskdb:problem:reauthentication-required`. */
  readonly type: string

  constructor(
    status: number,
    message: string,
    problems: Problem[] = [],
    requestId = '',
    type = '',
  ) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.problems = problems
    this.requestId = requestId
    this.type = type
  }

  get unauthorized(): boolean {
    return this.status === 401
  }

  get notFound(): boolean {
    return this.status === 404
  }
}

/** The server could not be reached at all. */
export const OFFLINE = 0

export type Answer<T> = {
  data?: T
  error?: unknown
  request?: Request
  response?: Response
}

/** Called when the server no longer knows the session. */
let onUnauthorized: () => void = () => {}

/** Sets what happens when the session has ended. */
export function whenSessionEnds(handler: () => void) {
  onUnauthorized = handler
}

/** A successful write tells the page that the server accepts writes again. */
function noteWritten(request: Request | undefined) {
  if (request && request.method !== 'GET' && request.method !== 'HEAD') noteWritable() // M5-S08
}

/** Reports a refused request, and does not return. */
function fail<T>({ error, response }: Answer<T>): never {
  const problem = toApiError(error, response?.status)
  if (problem.type === READ_ONLY_PROBLEM) noteReadOnly() // M5-S08
  if (problem.unauthorized) {
    onUnauthorized()
  }
  throw problem
}

/**
 * Waits for a request and gives its answer. A refused request throws an
 * ApiError with the status, the words of the server and the request id.
 */
export async function unwrap<T>(answer: PromiseLike<Answer<T>>): Promise<T> {
  const settled = await answer
  if (settled.response?.ok && settled.data !== undefined) {
    noteWritten(settled.request)
    return settled.data
  }
  return fail(settled)
}

/** Like unwrap, for a request that answers with no content: success is the status. */
export async function unwrapEmpty(answer: PromiseLike<Answer<unknown>>): Promise<void> {
  const settled = await answer
  if (settled.response?.ok) {
    noteWritten(settled.request)
    return
  }
  fail(settled)
}

/** Any failure in the one shape: an ApiError. For a request made outside the SDK. */
export function toApiError(error: unknown, status = 0): ApiError {
  if (error instanceof ApiError) {
    return error
  }
  if (status === OFFLINE || error instanceof TypeError) {
    return new ApiError(OFFLINE, 'The server could not be reached.')
  }
  if (isProblem(error)) {
    const details = (error.errors ?? []).map((e) => ({
      field: (e.location ?? '').split('.').pop() ?? '',
      message: e.message ?? '',
    }))
    // The detail usually repeats the first message; say each thing once.
    const said = new Set<string>()
    const messages: string[] = []
    for (const message of [error.detail ?? '', ...details.map((d) => d.message)]) {
      if (message && !said.has(message)) {
        said.add(message)
        messages.push(message)
      }
    }
    return new ApiError(
      error.status ?? status,
      messages.join(' ') || GENERIC_ERROR,
      details,
      error.request_id ?? '',
      error.type ?? '',
    )
  }
  if (typeof error === 'string' && error) {
    return new ApiError(status, error)
  }
  return new ApiError(status, GENERIC_ERROR)
}

/** The words for an error, whatever its shape. */
export function describe(error: unknown): string {
  return error instanceof Error ? error.message : 'Something went wrong.'
}

/** Whether the server asks the person to confirm who they are before a sensitive action. */
export function needsReauthentication(error: unknown): boolean {
  return error instanceof ApiError && error.type === 'urn:deskdb:problem:reauthentication-required'
}

/** Whether a workspace refused the request because the session has no second factor. */
export function needsTwoFactor(error: unknown): boolean {
  return error instanceof ApiError && error.type === 'urn:deskdb:problem:two-factor-required'
}

/** Whether the server refused a change because its disk is almost full (read-only mode). */
export function isReadOnly(error: unknown): boolean {
  return error instanceof ApiError && error.type === READ_ONLY_PROBLEM
}

/** Whether an error says that a particular thing was not found. */
export function missing(error: unknown): boolean {
  return error instanceof ApiError && error.notFound
}

function isProblem(value: unknown): value is ErrorModel & { request_id?: string } {
  return typeof value === 'object' && value !== null && 'detail' in value && 'status' in value
}
