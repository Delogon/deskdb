// A server in memory for the tests of the page editor.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { createMemoryHistory, RouterProvider } from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import { vi } from 'vitest'
import { ToastProvider } from '../../../components/Toast'
import type { Page, PageBlock, PageProblem, PageVariable } from '../../../lib/api/pages'
import { I18nProvider } from '../../../lib/i18n'
import { createAppRouter } from '../../../router'
import type { BlockInfo } from './api'
import kinds from './catalogue.gen.jsonl?raw'
import { tables } from './testMocks'

/** The kinds of blocks as the server describes them. */
export const catalogue: BlockInfo[] = kinds
  .trim()
  .split('\n')
  .map((line) => JSON.parse(line))

export const block = (
  id: string,
  type: string,
  at: [number, number, number, number],
  props: Record<string, unknown> = {},
): PageBlock => ({ id, type, x: at[0], y: at[1], w: at[2], h: at[3], props })

export interface Server {
  page: Page
  versions: Page[]
  /** What the check of a document answers. */
  problems: (page: Page) => PageProblem[]
  /** The bodies of the saves, without the dry runs. */
  saves: Record<string, unknown>[]
  /** Writes the page as somebody else would. */
  write: (change: Partial<Page>) => void
}

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': status < 300 ? 'application/json' : 'application/problem+json' },
  })

/** Answers the requests of the editor. */
export function startServer(blocks: PageBlock[] = [], variables: PageVariable[] = []): Server {
  const first: Page = {
    id: 'p1',
    baseId: 'b1',
    name: 'My page',
    icon: '',
    position: 0,
    access: 'base',
    version: 1,
    document: { version: 1, variables, blocks },
    canEdit: true,
    createdAt: '2026-01-01T10:00:00Z',
    updatedAt: '2026-01-01T10:00:00Z',
  }
  const server: Server = {
    page: first,
    versions: [first],
    problems: () => [],
    saves: [],
    write: (change) => {
      server.page = { ...server.page, ...change, version: server.page.version + 1 }
      server.versions.push(server.page)
    },
  }
  const told = (page: Page) => ({
    version: page.version,
    name: page.name,
    icon: page.icon,
    document: page.document,
    authorName: page.version === 1 ? 'Ada' : 'Grace',
    source: 'web',
    createdAt: page.updatedAt,
  })
  const answer = async (request: Request): Promise<Response> => {
    const url = new URL(request.url)
    const path = url.pathname.replace('/api/v1', '')
    const body = request.method === 'GET' ? {} : JSON.parse((await request.text()) || '{}')
    if (path === '/page-blocks') return json({ blocks: catalogue })
    if (path === '/pages/p1/data') return json({ blocks: {} })
    if (path === '/pages/p1/versions') {
      return json({ versions: server.versions.map(told).reverse() })
    }
    const [, version, restore] = /^\/pages\/p1\/versions\/(\d+)(\/restore)?$/.exec(path) ?? []
    if (version) {
      const old = server.versions[Number(version) - 1] as Page
      if (!restore) return json(told(old))
      server.write({ document: old.document, name: old.name, icon: old.icon })
      return json(server.page)
    }
    if (path === '/pages/p1' && request.method === 'PATCH') {
      const { baseVersion, ...change } = body as Partial<Page> & { baseVersion?: number }
      const problems = change.document ? server.problems({ ...server.page, ...change }) : []
      if (url.searchParams.get('dryRun') === 'true') return json({ ...server.page, problems })
      server.saves.push(body)
      if (problems.length) return json({ status: 422, detail: 'Problems.', problems }, 422)
      if (baseVersion !== undefined && baseVersion !== server.page.version) {
        return json({ status: 409, detail: 'Changed.' }, 409)
      }
      server.write(change)
      return json(server.page)
    }
    if (path === '/pages/p1') return json(server.page)
    if (path === '/bases/b1/pages') return json({ pages: [server.page] })
    const found = tables.find(({ id }) => path === `/tables/${id}`)
    if (found) return json(found)
    if (path === '/bases/b1/automations') return json([])
    return json({ status: 404, detail: `No ${path}` }, 404)
  }
  vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) =>
    answer(new Request(input, init)),
  )
  return server
}

/** Opens the page in the editor. */
export async function openEditor() {
  // jsdom has no modal dialogs.
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true
  }
  HTMLDialogElement.prototype.close = function () {
    this.open = false
  }
  const router = createAppRouter(
    createMemoryHistory({ initialEntries: ['/bases/b1/pages/p1?edit=1'] }),
  )
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <I18nProvider>
        <ToastProvider>
          <RouterProvider router={router} />
        </ToastProvider>
      </I18nProvider>
    </QueryClientProvider>,
  )
  await screen.findByRole('toolbar', { name: 'Page editor' }, { timeout: 5000 })
  await vi.waitFor(() => {
    const add = screen.getByRole<HTMLButtonElement>('button', { name: 'Add block' })
    if (add.getAttribute('aria-disabled')) throw new Error('the kinds of blocks are not there yet')
  })
  return { router, client }
}
