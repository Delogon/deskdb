import type { GridColumn } from '@deskdb/grid'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { FormSettings } from '../lib/formConditions'
import { I18nProvider } from '../lib/i18n'
import { FormView } from './FormView'

const fields: GridColumn[] = [
  { id: 'title', name: 'Title', type: 'text' },
  { id: 'notes', name: 'Notes', type: 'longText' },
  { id: 'urgent', name: 'Urgent', type: 'checkbox' },
]

function renderForm(settings?: FormSettings) {
  const onConfigure = vi.fn(async (_settings: FormSettings) => {})
  const onCreate = vi.fn(async (_values: Record<string, unknown>) => 'record-1')
  render(
    <I18nProvider>
      <FormView
        name="Intake"
        fields={fields}
        settings={settings}
        locked={false}
        onConfigure={onConfigure}
        onCreate={onCreate}
        onUpload={async () => {}}
      />
    </I18nProvider>,
  )
  return { onConfigure, onCreate }
}

const openEditor = () => fireEvent.click(screen.getByRole('button', { name: 'Configure form' }))

describe('FormView', () => {
  it('renders the form fields in the saved order', () => {
    renderForm({
      fields: [{ fieldId: 'urgent' }, { fieldId: 'title' }, { fieldId: 'notes' }],
    })
    const labels = Array.from(document.querySelectorAll('label')).map(
      (label) => label.textContent ?? '',
    )
    const urgent = labels.findIndex((text) => text.includes('Urgent'))
    const notes = labels.findIndex((text) => text.includes('Notes'))
    expect(urgent).toBeGreaterThanOrEqual(0)
    expect(urgent).toBeLessThan(notes)
  })

  it('reorders a field with the arrow keys on its handle', async () => {
    const { onConfigure } = renderForm({
      fields: [{ fieldId: 'title' }, { fieldId: 'notes' }, { fieldId: 'urgent' }],
    })
    openEditor()
    const handle = screen.getByRole('button', { name: 'Reorder Urgent' })
    handle.focus()
    fireEvent.keyDown(handle, { key: 'ArrowUp' })
    expect(screen.getByText('Urgent is now number 2 of 3.')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onConfigure).toHaveBeenCalled())
    const saved = onConfigure.mock.calls[0]?.[0] as FormSettings
    expect(saved.fields.map((field) => field.fieldId)).toEqual(['title', 'urgent', 'notes'])
  })

  it('reorders a field by dragging its handle onto another one', async () => {
    const { onConfigure } = renderForm({
      fields: [{ fieldId: 'title' }, { fieldId: 'notes' }, { fieldId: 'urgent' }],
    })
    openEditor()
    const handle = screen.getByRole('button', { name: 'Reorder Notes' })
    const dataTransfer = { effectAllowed: '', setData: vi.fn() }
    fireEvent.dragStart(handle, { dataTransfer })
    const rows = screen.getAllByRole('listitem')
    fireEvent.dragOver(rows[0] as HTMLElement, { dataTransfer })
    fireEvent.drop(rows[0] as HTMLElement, { dataTransfer })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onConfigure).toHaveBeenCalled())
    const saved = onConfigure.mock.calls[0]?.[0] as FormSettings
    expect(saved.fields.map((field) => field.fieldId)).toEqual(['notes', 'title', 'urgent'])
  })

  it('hides a field on the form without losing its settings', async () => {
    const { onConfigure } = renderForm({
      fields: [{ fieldId: 'title' }, { fieldId: 'notes', label: 'Details' }],
    })
    openEditor()
    const row = screen.getByText('Notes').closest('li') as HTMLElement
    fireEvent.click(within(row).getByRole('checkbox', { name: 'Shown on the form' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onConfigure).toHaveBeenCalled())
    const saved = onConfigure.mock.calls[0]?.[0] as FormSettings
    const notes = saved.fields.find((field) => field.fieldId === 'notes')
    expect(notes?.hidden).toBe(true)
    expect(notes?.label).toBe('Details')
  })

  it('shows a conditional field only while its condition holds', async () => {
    renderForm({
      fields: [
        { fieldId: 'title' },
        { fieldId: 'urgent' },
        {
          fieldId: 'notes',
          conditions: [{ fieldId: 'urgent', operator: 'is', value: 'true' }],
        },
      ],
    })
    expect(screen.queryByText('Notes')).toBeNull()
    fireEvent.click(screen.getByRole('checkbox', { name: /Urgent/ }))
    expect(screen.getByText('Notes')).toBeTruthy()
    fireEvent.click(screen.getByRole('checkbox', { name: /Urgent/ }))
    expect(screen.queryByText('Notes')).toBeNull()
  })

  it('submits only the fields the form shows', async () => {
    const { onCreate } = renderForm({
      fields: [
        { fieldId: 'title' },
        { fieldId: 'urgent' },
        {
          fieldId: 'notes',
          required: true,
          conditions: [{ fieldId: 'urgent', operator: 'is', value: 'true' }],
        },
      ],
    })
    fireEvent.change(screen.getByLabelText(/Title/), { target: { value: 'Launch' } })
    fireEvent.click(screen.getByRole('button', { name: 'Submit record' }))
    await waitFor(() => expect(onCreate).toHaveBeenCalled())
    expect(onCreate.mock.calls[0]?.[0]).toEqual({ title: 'Launch', urgent: false })

    fireEvent.click(screen.getByRole('button', { name: 'Submit another' }))
    // With the condition met the field is shown, required and part of the
    // record; the browser refuses to submit it empty.
    fireEvent.change(screen.getByLabelText(/Title/), { target: { value: 'Launch' } })
    fireEvent.click(screen.getByRole('checkbox', { name: /Urgent/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Submit record' }))
    expect(screen.getByLabelText(/Notes/)).toBeTruthy()
    expect(onCreate).toHaveBeenCalledTimes(1)
    fireEvent.change(screen.getByLabelText(/Notes/), { target: { value: 'Details' } })
    fireEvent.click(screen.getByRole('button', { name: 'Submit record' }))
    await waitFor(() => expect(onCreate).toHaveBeenCalledTimes(2))
    expect(onCreate.mock.calls[1]?.[0]).toEqual({
      title: 'Launch',
      urgent: true,
      notes: 'Details',
    })
  })

  it('renders the cover, theme and accent of the form', () => {
    renderForm({
      cover: { imageUrl: 'https://example.org/banner.png', height: 'large' },
      theme: 'dark',
      accent: '#aabbcc',
      fields: [{ fieldId: 'title' }],
    })
    const cover = document.querySelector('img') as HTMLImageElement
    expect(cover.getAttribute('src')).toBe('https://example.org/banner.png')
    expect(cover.getAttribute('alt')).toBe('')
    expect(cover.className).toContain('h-64')
    const card = screen
      .getByRole('heading', { name: 'Intake' })
      .closest('div[class*="rounded-2xl"]')
    const style = (card as HTMLElement).style
    expect(style.colorScheme).toBe('dark')
    expect(style.getPropertyValue('--db-accent')).toBe('#aabbcc')
    expect(style.getPropertyValue('--db-accent-soft')).toContain('color-mix')
    // The buttons inside the card use the accent, so a reader can see it.
    expect(screen.getByRole('button', { name: 'Submit record' }).className).toContain(
      'var(--db-accent-soft)',
    )
  })

  it('saves labels, help text, required flags and the appearance from the editor', async () => {
    const { onConfigure } = renderForm({
      fields: [{ fieldId: 'title' }, { fieldId: 'notes' }],
    })
    openEditor()
    const notes = screen.getByText('Notes').closest('li') as HTMLElement
    fireEvent.change(within(notes).getByLabelText('Field label'), { target: { value: 'Details' } })
    fireEvent.change(within(notes).getByLabelText('Help text'), { target: { value: 'Anything' } })
    fireEvent.click(within(notes).getByRole('checkbox', { name: 'Required' }))
    fireEvent.change(screen.getByLabelText('Cover image address'), {
      target: { value: ' https://example.org/cover.png ' },
    })
    fireEvent.change(screen.getByLabelText('Cover height'), { target: { value: 'small' } })
    fireEvent.change(screen.getByLabelText('Theme'), { target: { value: 'dark' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onConfigure).toHaveBeenCalled())
    expect(onConfigure.mock.calls[0]?.[0]).toEqual({
      cover: { imageUrl: 'https://example.org/cover.png', height: 'small' },
      theme: 'dark',
      fields: [
        { fieldId: 'title' },
        { fieldId: 'notes', label: 'Details', help: 'Anything', required: true },
      ],
    })
  })

  it('shows what a condition does while it is being edited', () => {
    renderForm({
      fields: [
        { fieldId: 'title' },
        { fieldId: 'urgent' },
        {
          fieldId: 'notes',
          conditions: [{ fieldId: 'urgent', operator: 'is', value: 'true' }],
        },
      ],
    })
    openEditor()
    // The checkbox is unticked, so the notes are hidden by their condition.
    const notes = () => screen.getByText('Notes').closest('li') as HTMLElement
    expect(within(notes()).getByText('Hidden by its condition')).toBeTruthy()
    expect(within(notes()).getByText('Shown when Urgent is ticked.')).toBeTruthy()
    fireEvent.click(within(notes()).getByRole('button', { name: 'Remove condition' }))
    expect(within(notes()).queryByText('Hidden by its condition')).toBeNull()
    // Nothing was saved by editing alone.
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.getByRole('button', { name: 'Configure form' })).toBeTruthy()
    expect(screen.queryByText('Notes')).toBeNull()
  })

  it('does not offer a condition for a field the table requires', () => {
    render(
      <I18nProvider>
        <FormView
          name="Intake"
          fields={[
            { id: 'title', name: 'Title', type: 'text', required: true },
            { id: 'notes', name: 'Notes', type: 'longText' },
          ]}
          settings={{ fields: [{ fieldId: 'title' }, { fieldId: 'notes' }] }}
          locked={false}
          onConfigure={async () => {}}
          onCreate={async () => 'record-1'}
          onUpload={async () => {}}
        />
      </I18nProvider>,
    )
    openEditor()
    const row = (name: string) => screen.getByText(name).closest('li') as HTMLElement
    // The server refuses a condition on such a field, so the editor keeps
    // it always shown and offers no condition for it.
    expect(
      within(row('Title')).getByRole('checkbox', { name: 'Shown on the form' }),
    ).toHaveProperty('disabled', true)
    expect(
      within(row('Title')).getByRole('button', { name: 'Show only under a condition' }),
    ).toHaveProperty('disabled', true)
    expect(
      within(row('Notes')).getByRole('button', { name: 'Show only under a condition' }),
    ).toHaveProperty('disabled', false)
  })

  it('submits the help text and the required flag of a table field', async () => {
    const onCreate = vi.fn(async (_values: Record<string, unknown>) => 'record-1')
    render(
      <I18nProvider>
        <FormView
          name="Intake"
          fields={[
            { id: 'title', name: 'Title', type: 'text', description: 'One line' },
            { id: 'notes', name: 'Notes', type: 'longText', required: true },
          ]}
          settings={{ fields: [{ fieldId: 'title' }, { fieldId: 'notes' }] }}
          locked={false}
          onConfigure={async () => {}}
          onCreate={onCreate}
          onUpload={async () => {}}
        />
      </I18nProvider>,
    )
    expect(screen.getByText('One line')).toBeTruthy()
    // A field the table requires is marked, and the browser refuses to
    // submit it empty: the notes carry the required attribute.
    expect(screen.getByLabelText(/Notes/)).toHaveProperty('required', true)
    fireEvent.change(screen.getByLabelText(/Title/), { target: { value: 'Launch' } })
    fireEvent.change(screen.getByLabelText(/Notes/), { target: { value: 'Details' } })
    fireEvent.click(screen.getByRole('button', { name: 'Submit record' }))
    await waitFor(() => expect(onCreate).toHaveBeenCalled())
    expect(onCreate.mock.calls[0]?.[0]).toEqual({ title: 'Launch', notes: 'Details' })
  })
})
