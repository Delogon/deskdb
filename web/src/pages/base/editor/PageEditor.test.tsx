// @vitest-environment jsdom
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import axe from 'axe-core'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { pageKeys } from '../../../lib/api/pages'
import { block, openEditor, startServer } from './testing'

vi.mock('../../../components/AppShell', async () => ({
  AppShell: (await import('./testMocks')).AppShell,
}))
vi.mock('../TableTabBar', () => ({ TableTabBar: () => <nav aria-label="Tables">tabs</nav> }))
vi.mock('../../../lib/realtime-context', async () => (await import('./testMocks')).realtime)
vi.mock('../../../lib/api/queries', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../../lib/api/queries')>()),
  ...(await import('./testMocks')).queries(),
}))

const two = () => [
  block('b1', 'heading', [0, 0, 12, 1], { text: 'Overview', level: 1 }),
  block('b2', 'text', [0, 1, 6, 2], { markdown: 'Some words' }),
]
const button = (name: string | RegExp) => screen.getByRole<HTMLButtonElement>('button', { name })
const off = (name: string) => button(name).getAttribute('aria-disabled') === 'true'
const click = (name: string | RegExp) => fireEvent.click(button(name))
const handle = (name: string | RegExp) => screen.findByRole('button', { name })
const panel = () => within(screen.getByRole('complementary', { name: 'Properties' }))
const rect = (id: string) => {
  const host = document.querySelector<HTMLElement>(`[data-editor-block="${id}"]`)
  return [host?.style.gridColumn, host?.style.gridRow]
}
const add = async (name: RegExp) => {
  click('Add block')
  const dialog = within(await screen.findByRole('dialog'))
  fireEvent.click(dialog.getByRole('button', { name }))
  return dialog
}

beforeEach(() => {
  localStorage.setItem('deskdb_locale', 'en')
  window.scrollTo = () => {}
  vi.stubGlobal('confirm', () => true)
})

describe('the page editor', () => {
  it('moves and resizes a block with the keyboard, and says where it is', async () => {
    const server = startServer(two())
    await openEditor()
    const grip = await handle('Move Text (Text)')
    expect(grip.getAttribute('aria-describedby')).toBeTruthy()
    fireEvent.keyDown(grip, { key: 'ArrowRight' })
    await screen.findByText('Text: column 2, row 2, 6 wide, 2 high.')
    fireEvent.keyDown(await handle('Move Text (Text)'), { key: 'ArrowDown', shiftKey: true })
    await screen.findByText('Text: column 2, row 2, 6 wide, 3 high.')
    fireEvent.keyDown(await handle('Move Text (Text)'), { key: 'ArrowLeft', shiftKey: true })
    await screen.findByText('Text: column 2, row 2, 5 wide, 3 high.')
    expect(rect('b2')).toEqual(['2 / span 5', '2 / span 3'])
    click('Save')
    await waitFor(() => expect(server.page.version).toBe(2))
    expect(server.saves).toHaveLength(1)
    expect(server.saves[0]?.baseVersion).toBe(1)
    expect(server.page.document.blocks[1]).toMatchObject({ x: 1, y: 1, w: 5, h: 3 })
  })

  it('undoes and redoes, with buttons and keys', async () => {
    startServer(two())
    await openEditor()
    fireEvent.click(await handle('Move Overview (Heading)'))
    fireEvent.change(panel().getByLabelText('Text'), { target: { value: 'Shop' } })
    await handle('Move Shop (Heading)')
    click('Undo')
    await handle('Move Overview (Heading)')
    expect(panel().getByLabelText<HTMLInputElement>('Text').value).toBe('Overview')
    fireEvent.keyDown(document.body, { key: 'z', ctrlKey: true, shiftKey: true })
    await handle('Move Shop (Heading)')
    fireEvent.keyDown(document.body, { key: 'z', ctrlKey: true })
    await handle('Move Overview (Heading)')
    // Back at what is saved, there is nothing to save.
    expect(off('Save')).toBe(true)
    // A text field keeps the undo of the browser.
    click('Redo')
    fireEvent.keyDown(panel().getByLabelText('Text'), { key: 'z', ctrlKey: true })
    await handle('Move Shop (Heading)')
  })

  it('duplicates and removes a block, and the focus stays on the page', async () => {
    const server = startServer(two())
    await openEditor()
    fireEvent.click(await handle('Move Text (Text)'))
    fireEvent.click(panel().getByRole('button', { name: 'Duplicate' }))
    await waitFor(() => expect(document.activeElement?.getAttribute('data-handle')).toBe('b3'))
    expect(rect('b3')).toEqual(['1 / span 6', '4 / span 2'])
    fireEvent.keyDown(await handle('Move Text 2 (Text)'), { key: 'Delete' })
    await waitFor(() => expect(screen.queryByRole('button', { name: /^Move Text 2/ })).toBeNull())
    await waitFor(() => expect(document.activeElement?.hasAttribute('data-handle')).toBe(true))
    expect(server.saves).toEqual([])
  })

  it('adds a record with its variable and a filter that chooses it, in one step', async () => {
    const server = startServer()
    await openEditor()
    const dialog = await add(/^Record/)
    fireEvent.change(dialog.getByLabelText('Which table?'), { target: { value: 'products' } })
    fireEvent.click(dialog.getByRole('button', { name: 'Add' }))
    await handle('Move Record (Record)')
    click('Save')
    await waitFor(() => expect(server.page.version).toBe(2))
    const { variables, blocks } = server.page.document
    expect(variables).toEqual([{ name: 'products', type: 'record', tableId: 'products' }])
    const filter = blocks.find((one) => one.type === 'filter')
    const record = blocks.find((one) => one.type === 'record')
    expect(filter?.props).toEqual({ variable: 'products' })
    expect(record?.props).toMatchObject({
      tableId: 'products',
      record: 'products',
      fieldIds: ['products-name', 'pieces'],
    })
    expect(filter?.y).toBeLessThan(record?.y ?? 0)
    click('Undo')
    await screen.findByText('This page has no blocks yet.')
  })

  it('finds a block by its name or purpose', async () => {
    startServer()
    await openEditor()
    click('Add block')
    const dialog = within(await screen.findByRole('dialog'))
    const search = dialog.getByRole('searchbox', { name: 'Search the blocks' })
    fireEvent.change(search, { target: { value: 'pie' } })
    expect(dialog.getByRole('button', { name: /^Chart/ })).toBeTruthy()
    expect(dialog.queryByRole('button', { name: /^Heading/ })).toBeNull()
    fireEvent.change(search, { target: { value: 'zzz' } })
    dialog.getByText('No block matches.')
  })

  it('shows a problem beside its property, and does not save it', async () => {
    const server = startServer(two())
    server.problems = ({ document: { blocks } }) =>
      blocks[0]?.props.text === 'Bad'
        ? [{ blockId: 'b1', path: 'props.text', code: 'invalid', message: 'Not that word.' }]
        : []
    await openEditor()
    fireEvent.click(await handle('Move Overview (Heading)'))
    fireEvent.change(panel().getByLabelText('Text'), { target: { value: 'Bad' } })
    await panel().findByText('Not that word.')
    const input = panel().getByLabelText('Text')
    expect(input.getAttribute('aria-invalid')).toBe('true')
    const described = input.getAttribute('aria-describedby')?.split(' ') ?? []
    expect(described.map((id) => document.getElementById(id)?.textContent).join()).toContain(
      'Not that word.',
    )
    button('1 problem')
    click('Save')
    await screen.findByText('The page was not saved: it still has problems.')
    expect(server.page.version).toBe(1)
  })

  it('shows an old version and restores it', async () => {
    const server = startServer(two())
    server.write({ document: { version: 1, variables: [], blocks: [] } })
    await openEditor()
    await screen.findByText('This page has no blocks yet.')
    click('Version history')
    fireEvent.click(await screen.findByRole('button', { name: /^Version 1/ }))
    await screen.findByText('Some words')
    expect(screen.queryByRole('button', { name: /^Move/ })).toBeNull()
    expect(server.page.version).toBe(2)
    click('Restore this version')
    await handle('Move Overview (Heading)')
    expect(server.page.version).toBe(3)
    expect(server.page.document.blocks).toHaveLength(2)
    expect(off('Save')).toBe(true)
  })

  it('takes over what others save while nothing is changed', async () => {
    const server = startServer(two())
    const { client } = await openEditor()
    await handle('Move Overview (Heading)')
    server.write({ name: 'Their page' })
    await client.invalidateQueries({ queryKey: pageKeys.page('p1') })
    await screen.findByRole('heading', { name: 'Their page' })
    expect(screen.queryByRole('button', { name: 'Keep mine' })).toBeNull()
  })

  it('shows what others changed when a save finds it, and keeps either', async () => {
    const server = startServer(two())
    await openEditor()
    fireEvent.keyDown(await handle('Move Text (Text)'), { key: 'ArrowRight' })
    server.write({
      document: {
        version: 1,
        variables: [],
        blocks: [block('b1', 'heading', [0, 0, 12, 1], { text: 'Theirs' })],
      },
    })
    click('Save')
    const alert = await screen.findByText(
      'Somebody else saved this page while you were editing it.',
    )
    const banner = within(alert.closest('[role=alert]') as HTMLElement)
    await banner.findByText(/Grace/)
    banner.getByText('Theirs: changed')
    banner.getByText('Text: removed')
    expect(off('Save')).toBe(true)
    fireEvent.click(banner.getByRole('button', { name: 'Keep mine' }))
    click('Save')
    await waitFor(() => expect(server.page.version).toBe(3))
    expect(server.page.document.blocks).toHaveLength(2)
    expect(server.page.document.blocks[1]?.x).toBe(1)
  })

  it('changes the name and renames a variable everywhere', async () => {
    const server = startServer(
      [block('b1', 'filter', [0, 0, 6, 1], { variable: 'who' })],
      [{ name: 'who', type: 'person' }],
    )
    await openEditor()
    click('Page settings')
    fireEvent.change(panel().getAllByLabelText('Name')[0] as HTMLElement, {
      target: { value: 'Shop floor' },
    })
    fireEvent.click(panel().getByText('who'))
    const name = panel().getAllByLabelText('Name')[1] as HTMLElement
    fireEvent.change(name, { target: { value: 'owner' } })
    fireEvent.blur(name)
    await waitFor(() => expect(off('Save')).toBe(false))
    click('Save')
    await waitFor(() => expect(server.page.version).toBe(2))
    expect(server.page.name).toBe('Shop floor')
    expect(server.page.document.variables).toEqual([{ name: 'owner', type: 'person' }])
    expect(server.page.document.blocks[0]?.props).toEqual({ variable: 'owner' })
  })

  it('gives a request for an AI agent with the id of the page', async () => {
    startServer()
    await openEditor()
    click('Ask your AI to build this page')
    const request = await screen.findByLabelText<HTMLTextAreaElement>('Text for your AI agent')
    expect(request.value).toContain('Page id: p1')
    expect(request.value).toContain('/bases/b1/pages/p1')
    button('Connect an AI agent')
  })

  it('applies a position when its field is left, not while it is typed', async () => {
    startServer(two())
    await openEditor()
    fireEvent.click(await handle('Move Text (Text)'))
    const row = panel().getByLabelText<HTMLInputElement>('Row')
    fireEvent.change(row, { target: { value: '1' } })
    fireEvent.change(row, { target: { value: '12' } })
    expect(rect('b2')[1]).toBe('2 / span 2')
    fireEvent.keyDown(row, { key: 'Enter' })
    expect(rect('b2')[1]).toBe('12 / span 2')
    expect(rect('b1')[1]).toBe('1 / span 1')
    fireEvent.change(row, { target: { value: '' } })
    fireEvent.blur(row)
    expect(row.value).toBe('12')
  })

  it('keeps the names of blocks while they move, and says which one is removed', async () => {
    startServer([
      block('b1', 'text', [0, 0, 12, 1], { markdown: 'one' }),
      block('b2', 'text', [0, 1, 12, 1], { markdown: 'two' }),
    ])
    await openEditor()
    fireEvent.keyDown(await handle('Move Text 2 (Text)'), { key: 'ArrowUp' })
    await screen.findByText('Text 2: column 1, row 1, 12 wide, 1 high.')
    expect((await handle('Move Text 2 (Text)')).getAttribute('data-handle')).toBe('b2')
    fireEvent.keyDown(await handle('Move Text 2 (Text)'), { key: 'Delete' })
    await screen.findByText('Text 2 removed.')
  })

  it('keeps the focus on a control that is switched off', async () => {
    startServer(two())
    await openEditor()
    // Nothing to do yet: off, but still in the tab order.
    expect([button('Undo').disabled, off('Undo'), off('Save')]).toEqual([false, true, true])
    fireEvent.keyDown(await handle('Move Text (Text)'), { key: 'ArrowRight' })
    button('Undo').focus()
    click('Undo')
    expect(off('Undo')).toBe(true)
    expect(document.activeElement).toBe(button('Undo'))
  })

  it('says why a variable name is not used, and keeps it in the field', async () => {
    startServer([], [{ name: 'who', type: 'person' }])
    await openEditor()
    click('Page settings')
    fireEvent.click(panel().getByText('who'))
    const name = panel().getAllByLabelText<HTMLInputElement>('Name')[1] as HTMLInputElement
    for (const [typed, why] of [
      ['2nd', /a name begins with a letter/],
      ['today', /there is a variable “today” already/],
    ] as const) {
      fireEvent.change(name, { target: { value: typed } })
      fireEvent.blur(name)
      expect(name.value).toBe(typed)
      expect(name.getAttribute('aria-invalid')).toBe('true')
      panel().getByText(why)
    }
    expect(off('Save')).toBe(true)
  })

  it('moves the focus on when an entry is removed', async () => {
    startServer(
      [],
      [
        { name: 'who', type: 'person' },
        { name: 'when', type: 'date' },
      ],
    )
    await openEditor()
    click('Page settings')
    fireEvent.click(panel().getByText('who'))
    click('Remove who')
    await waitFor(() => expect(document.activeElement?.textContent).toContain('when'))
    expect(document.activeElement?.tagName).toBe('SUMMARY')
  })

  it('opens the properties over the page on a small screen', async () => {
    // Narrower than the panel needs.
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false,
      media: query,
      addEventListener: () => {},
      removeEventListener: () => {},
    }))
    try {
      startServer(two())
      await openEditor()
      expect(screen.queryByRole('complementary', { name: 'Properties' })).toBeNull()
      const grip = await handle('Move Text (Text)')
      fireEvent.keyDown(grip, { key: 'ArrowRight' })
      expect(screen.queryByRole('dialog')).toBeNull()
      fireEvent.click(await handle('Move Text (Text)'))
      const sheet = within(await screen.findByRole('dialog', { name: 'Text' }))
      expect(sheet.getByLabelText<HTMLInputElement>('Column').value).toBe('2')
      click('More actions')
      expect(screen.getByRole('menuitem', { name: 'Redo' })).toHaveProperty('disabled', true)
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('has no accessibility violations', async () => {
    startServer(
      [...two(), block('b3', 'list', [0, 3, 12, 4], { tableId: 'orders', fieldIds: ['due'] })],
      [{ name: 'who', type: 'person' }],
    )
    await openEditor()
    const check = async (state: string) => {
      const result = await axe.run(document.body, {
        // jsdom paints nothing.
        rules: { 'color-contrast': { enabled: false } },
      })
      expect(result.violations.map((v) => `${state}: ${v.id}: ${v.nodes[0]?.html}`)).toEqual([])
    }
    fireEvent.click(await handle(/^Move List/))
    await panel().findByLabelText('Table')
    await check('a block')
    click('Page settings')
    fireEvent.click(panel().getByText('who'))
    await check('the settings')
    click('Version history')
    await screen.findByRole('button', { name: /^Version 1/ })
    await check('the history')
    click('Add block')
    await screen.findByRole('dialog')
    await check('the catalogue')
  })
})
