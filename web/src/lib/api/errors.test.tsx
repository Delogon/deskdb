import { act, renderHook, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { saveAnswer } from '../download'
import { noteReadOnly, READ_ONLY_PROBLEM, useReadOnly } from '../readOnly'
import { ApiError, unwrap, unwrapEmpty, whenSessionEnds } from './errors'

const answer = (status: number, extra: object = {}, method = 'POST') => ({
  response: new Response(null, { status }),
  request: new Request('http://localhost/x', { method }),
  ...extra,
})

afterEach(() => whenSessionEnds(() => {}))

const watchReadOnly = () => renderHook(() => useReadOnly()).result

it('counts a write with no content as a success and clears the read-only state', async () => {
  const readOnly = watchReadOnly()
  act(() => noteReadOnly())
  expect(readOnly.current).toBe(true)
  await act(() => unwrapEmpty(Promise.resolve(answer(204))))
  expect(readOnly.current).toBe(false)
})

it('does not clear the read-only state on a read', async () => {
  const readOnly = watchReadOnly()
  act(() => noteReadOnly())
  await unwrap(Promise.resolve({ ...answer(200, {}, 'GET'), data: {} }))
  expect(readOnly.current).toBe(true)
  await unwrapEmpty(Promise.resolve(answer(204)))
})

it('ends the session on a 401 with no content, and records a read-only refusal', async () => {
  const readOnly = watchReadOnly()
  const ended = vi.fn()
  whenSessionEnds(ended)
  await expect(
    unwrapEmpty(Promise.resolve(answer(401, { error: { status: 401, detail: 'Sign in' } }))),
  ).rejects.toMatchObject({ status: 401 })
  expect(ended).toHaveBeenCalledOnce()

  await expect(
    unwrapEmpty(
      Promise.resolve(
        answer(503, { error: { status: 503, detail: 'Disk full', type: READ_ONLY_PROBLEM } }),
      ),
    ),
  ).rejects.toBeInstanceOf(ApiError)
  await waitFor(() => expect(readOnly.current).toBe(true))
})

it('saves a file the server sent, and refuses like any other request', async () => {
  const create = vi.fn(() => 'blob:x')
  Object.assign(URL, { createObjectURL: create, revokeObjectURL: vi.fn() })
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
  const saved: string[] = []
  vi.spyOn(HTMLAnchorElement.prototype, 'download', 'set').mockImplementation((name) => {
    saved.push(name)
  })

  const response = new Response('a,b', {
    status: 200,
    headers: { 'Content-Disposition': 'attachment; filename="events.csv"' },
  })
  await saveAnswer(
    Promise.resolve({
      data: new Blob(['a,b']),
      response,
      request: new Request('http://localhost/x'),
    }),
    'fallback.csv',
  )
  expect(click).toHaveBeenCalledOnce()
  expect(saved).toEqual(['events.csv'])

  const ended = vi.fn()
  whenSessionEnds(ended)
  await expect(
    saveAnswer(Promise.resolve(answer(401, { error: { status: 401, detail: 'Sign in' } })), 'x'),
  ).rejects.toBeInstanceOf(ApiError)
  expect(ended).toHaveBeenCalledOnce()
  expect(click).toHaveBeenCalledOnce()
})
