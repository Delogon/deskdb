import { beforeEach, expect, it, vi } from 'vitest'

const sdk = vi.hoisted(() => ({
  previewImport: vi.fn(),
  importRecords: vi.fn(),
  exportRecords: vi.fn(),
  exportBaseTemplate: vi.fn(),
}))
vi.mock('./api/generated', async (original) => ({
  ...(await original<typeof import('./api/generated')>()),
  ...sdk,
}))

import { whenSessionEnds } from './api/errors'
import { commitImport, downloadExport, downloadTemplate, requestImportPreview } from './transfer'

const ok = (data: unknown, headers: HeadersInit = {}) => ({
  data,
  response: new Response(null, { status: 200, headers }),
  request: new Request('http://localhost/x', { method: 'POST' }),
})

beforeEach(() => {
  for (const fn of Object.values(sdk)) fn.mockReset()
  Object.assign(URL, { createObjectURL: () => 'blob:x', revokeObjectURL: vi.fn() })
})

it('sends an import preview through the SDK and leaves out empty fields', async () => {
  sdk.previewImport.mockResolvedValue(ok({ columns: [] }))
  await requestImportPreview('t1', { text: 'a,b', delimiter: '', hasHeader: false })
  expect(sdk.previewImport).toHaveBeenCalledWith({
    path: { tableId: 't1' },
    body: { text: 'a,b', hasHeader: 'false' },
  })
})

it('commits an import with its plan as one text field', async () => {
  sdk.importRecords.mockResolvedValue(ok({ created: 1 }))
  const plan = { mode: 'append' as const, hasHeader: true, columns: [] }
  await commitImport('t1', { text: 'a,b' }, plan)
  expect(sdk.importRecords).toHaveBeenCalledWith({
    path: { tableId: 't1' },
    body: { text: 'a,b', plan: JSON.stringify(plan) },
  })
})

it('ends the session when an import is refused with a 401', async () => {
  const ended = vi.fn()
  whenSessionEnds(ended)
  sdk.importRecords.mockResolvedValue({
    error: { status: 401, detail: 'Sign in' },
    response: new Response(null, { status: 401 }),
    request: new Request('http://localhost/x', { method: 'POST' }),
  })
  await expect(
    commitImport('t1', { text: 'a' }, { mode: 'append', hasHeader: true, columns: [] }),
  ).rejects.toMatchObject({ status: 401 })
  expect(ended).toHaveBeenCalledOnce()
  whenSessionEnds(() => {})
})

it('downloads an export and a template as files', async () => {
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
  sdk.exportRecords.mockResolvedValue(
    ok(new Blob(['x']), { 'Content-Disposition': "attachment; filename*=UTF-8''a%20b.csv" }),
  )
  await downloadExport('t1', { format: 'csv' })
  expect(sdk.exportRecords).toHaveBeenCalledWith({
    path: { tableId: 't1' },
    body: { format: 'csv' },
    parseAs: 'blob',
  })
  sdk.exportBaseTemplate.mockResolvedValue(ok(new Blob(['{}'])))
  await downloadTemplate('b1', true)
  expect(sdk.exportBaseTemplate).toHaveBeenCalledWith({
    path: { baseId: 'b1' },
    query: { includeRecords: true },
    parseAs: 'blob',
  })
  expect(click).toHaveBeenCalledTimes(2)
})
