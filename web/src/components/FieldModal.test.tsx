import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { I18nProvider } from '../lib/i18n'
import { FieldModal, type FieldModalProps } from './FieldModal'

// The personal data control reads the server through its own queries (M6-A19).
vi.mock('./PersonalDataField', () => ({ PersonalDataField: () => null }))
vi.mock('./EmbeddingSettings', () => ({ EmbeddingSettings: () => null })) // M7-D12

function renderFieldModal(props: Partial<FieldModalProps> = {}) {
  const onClose = props.onClose ?? vi.fn()
  const onSubmit = props.onSubmit ?? vi.fn()
  const result = render(
    <I18nProvider>
      <FieldModal
        open={props.open ?? true}
        mode={props.mode ?? 'create'}
        initialField={props.initialField}
        users={props.users}
        fields={props.fields}
        linkFields={props.linkFields}
        loadTargetFields={props.loadTargetFields}
        tables={props.tables}
        tableId={props.tableId}
        pending={props.pending}
        error={props.error}
        dependencyPreview={props.dependencyPreview}
        onMerge={props.onMerge}
        merging={props.merging}
        onClose={onClose}
        onSubmit={onSubmit}
      />
    </I18nProvider>,
  )
  return { ...result, onClose, onSubmit }
}

describe('FieldModal', () => {
  beforeAll(() => {
    if (typeof HTMLDialogElement !== 'undefined') {
      if (!HTMLDialogElement.prototype.showModal) {
        HTMLDialogElement.prototype.showModal = function showModal() {
          this.setAttribute('open', '')
        }
      }
      if (!HTMLDialogElement.prototype.close) {
        HTMLDialogElement.prototype.close = function close() {
          this.removeAttribute('open')
          this.dispatchEvent(new Event('close'))
        }
      }
    }
  })

  beforeEach(() => {
    localStorage.setItem('deskdb_locale', 'en')
  })

  it('edits a formula and shows server diagnostics beside it', async () => {
    const onSubmit = vi.fn()
    renderFieldModal({ mode: 'create', onSubmit, error: 'formula line 1, column 2: unknown field' })
    const dialog = screen.getByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('Field name'), { target: { value: 'Total' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Formula' }))
    const formula = within(dialog).getByLabelText('Formula')
    fireEvent.change(formula, { target: { value: '{Price} + 1' } })
    expect(formula.getAttribute('aria-invalid')).toBe('true')
    expect(
      within(dialog).getAllByText('formula line 1, column 2: unknown field').length,
    ).toBeGreaterThan(0)
    const form = formula.closest('form')
    if (!form) throw new Error('Formula editor has no form')
    fireEvent.submit(form)
    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith(
        expect.objectContaining({ type: 'formula', options: { formula: '{Price} + 1' } }),
      ),
    )
  })

  it('shows dependent fields before saving a field edit', async () => {
    const { onSubmit } = renderFieldModal({
      mode: 'edit',
      initialField: { id: 'editor-field', name: 'Amount', type: 'number' },
      dependencyPreview: {
        error: null,
        isFetching: false,
        data: {
          direct: [
            {
              fieldId: 'reader',
              tableId: 'projects',
              name: 'Total',
              type: 'formula',
              tableName: 'Projects',
              path: ['editor-field', 'reader'],
              via: 'field',
            },
          ],
          transitive: [],
          total: 1,
        },
      },
    })
    expect(screen.getByText('"Total" in "Projects"')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalledOnce())
  })

  it('configures a read-only lookup through a link and target field', async () => {
    const onSubmit = vi.fn()
    renderFieldModal({
      linkFields: [{ id: 'link-id', name: 'Owners', targetTableId: 'people' }],
      loadTargetFields: async () => [{ id: 'target-id', name: 'Name' }],
      onSubmit,
    })
    fireEvent.click(screen.getByRole('button', { name: 'Lookup' }))
    fireEvent.change(screen.getByLabelText('Field name'), { target: { value: 'Owner name' } })
    fireEvent.change(screen.getByLabelText('Link field'), { target: { value: 'link-id' } })
    await screen.findByRole('option', { name: 'Name' })
    fireEvent.change(screen.getByLabelText('Target field'), { target: { value: 'target-id' } })
    fireEvent.change(screen.getByLabelText('Result'), { target: { value: 'last' } })
    const form = screen.getByLabelText('Field name').closest('form')
    expect(form).not.toBeNull()
    if (!form) return
    fireEvent.submit(form)
    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith(
        expect.objectContaining({
          type: 'lookup',
          required: false,
          unique: false,
          options: { linkFieldId: 'link-id', targetFieldId: 'target-id', mode: 'last' },
        }),
      ),
    )
  })

  it('renders field types grouped in categories and filters by name or keyword', () => {
    renderFieldModal({ mode: 'create' })

    const dialog = screen.getByRole('dialog')
    expect(within(dialog).getByText('Text')).toBeTruthy()
    expect(within(dialog).getByText('Numbers')).toBeTruthy()
    expect(within(dialog).getByText('Selection')).toBeTruthy()
    expect(within(dialog).getByText('Dates')).toBeTruthy()
    expect(within(dialog).getByText('People')).toBeTruthy()

    const expectedTypes = [
      'Single line text',
      'Long text',
      'Email',
      'URL',
      'Phone number',
      'Number',
      'Rating',
      'Auto number',
      'Single select',
      'Multiple select',
      'Checkbox',
      'Date',
      'Date & time',
      'Created time',
      'Last modified time',
      'Collaborator',
      'Created by',
      'Last modified by',
    ]
    for (const label of expectedTypes) {
      expect(within(dialog).getByRole('button', { name: label })).toBeTruthy()
    }

    const searchInput = within(dialog).getByRole('searchbox', { name: 'Search field types' })

    // Filter by keyword ("currency" -> Number)
    fireEvent.change(searchInput, { target: { value: 'currency' } })
    expect(within(dialog).getByRole('button', { name: 'Number' })).toBeTruthy()
    expect(within(dialog).queryByRole('button', { name: 'Checkbox' })).toBeNull()

    // Filter by name ("created")
    fireEvent.change(searchInput, { target: { value: 'created' } })
    expect(within(dialog).getByRole('button', { name: 'Created time' })).toBeTruthy()
    expect(within(dialog).getByRole('button', { name: 'Created by' })).toBeTruthy()
    expect(within(dialog).queryByRole('button', { name: 'Number' })).toBeNull()

    // No matches
    fireEvent.change(searchInput, { target: { value: 'zzzz-nonexistent' } })
    expect(within(dialog).getByText('No matching field types.')).toBeTruthy()
  })

  it('configures live number format, precision, and currency ISO code and submits', async () => {
    const onSubmit = vi.fn()
    renderFieldModal({ mode: 'create', onSubmit })

    const dialog = screen.getByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('Field name'), { target: { value: 'Price' } })
    fireEvent.change(within(dialog).getByLabelText('Description'), {
      target: { value: 'Unit price' },
    })

    fireEvent.click(within(dialog).getByRole('button', { name: 'Number' }))

    // Integer mode hides decimal places & currency
    expect(within(dialog).queryByLabelText('Decimal places')).toBeNull()
    expect(within(dialog).queryByLabelText('Currency (ISO code)')).toBeNull()

    // Switch to currency
    fireEvent.change(within(dialog).getByLabelText('Number format'), {
      target: { value: 'currency' },
    })

    const precisionInput = within(dialog).getByLabelText('Decimal places') as HTMLInputElement
    expect(precisionInput.value).toBe('2')
    fireEvent.change(precisionInput, { target: { value: '4' } })

    // Quick-pick preset then custom 3-letter ISO code
    fireEvent.click(within(dialog).getByRole('button', { name: 'USD' }))
    const currencyInput = within(dialog).getByLabelText('Currency (ISO code)') as HTMLInputElement
    expect(currencyInput.value).toBe('USD')
    fireEvent.change(currencyInput, { target: { value: 'chf' } })
    expect(currencyInput.value).toBe('CHF')

    fireEvent.change(within(dialog).getByLabelText('Default value'), {
      target: { value: '19.95' },
    })

    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledTimes(1)
    })
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'Price',
      type: 'number',
      description: 'Unit price',
      options: {
        format: 'currency',
        precision: 4,
        currency: 'CHF',
      },
      required: false,
      unique: false,
      defaultValue: 19.95,
    })
  })

  it('configures rating options, required/unique flags, and submits exact rating default', async () => {
    const onSubmit = vi.fn()
    renderFieldModal({ mode: 'create', onSubmit })

    const dialog = screen.getByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('Field name'), { target: { value: 'Priority' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Rating' }))

    fireEvent.change(within(dialog).getByLabelText('Maximum rating'), { target: { value: '7' } })
    fireEvent.change(within(dialog).getByLabelText('Icon'), { target: { value: 'flame' } })

    fireEvent.click(within(dialog).getByLabelText('Required'))
    fireEvent.click(within(dialog).getByLabelText('Unique values'))
    fireEvent.change(within(dialog).getByLabelText('Default value'), { target: { value: '6' } })

    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledTimes(1)
    })
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'Priority',
      type: 'rating',
      description: '',
      options: { max: 7, icon: 'flame' },
      required: true,
      unique: true,
      defaultValue: 6,
    })
  })

  it('hides validation & defaults for read-only/system types and hides unique for checkbox/multiSelect', () => {
    renderFieldModal({ mode: 'create' })
    const dialog = screen.getByRole('dialog')

    // Default text type shows Required, Unique, Default value
    expect(within(dialog).getByLabelText('Required')).toBeTruthy()
    expect(within(dialog).getByLabelText('Unique values')).toBeTruthy()
    expect(within(dialog).getByLabelText('Default value')).toBeTruthy()

    // Checkbox hides Unique values while keeping Required & Default value
    fireEvent.click(within(dialog).getByRole('button', { name: 'Checkbox' }))
    expect(within(dialog).getByLabelText('Required')).toBeTruthy()
    expect(within(dialog).queryByLabelText('Unique values')).toBeNull()
    expect(within(dialog).getByLabelText('Default value')).toBeTruthy()

    // MultiSelect hides Unique values
    fireEvent.click(within(dialog).getByRole('button', { name: 'Multiple select' }))
    expect(within(dialog).getByLabelText('Required')).toBeTruthy()
    expect(within(dialog).queryByLabelText('Unique values')).toBeNull()

    // System / read-only types hide Validation & Defaults completely
    for (const sysType of [
      'Auto number',
      'Created time',
      'Last modified time',
      'Created by',
      'Last modified by',
    ]) {
      fireEvent.click(within(dialog).getByRole('button', { name: sysType }))
      expect(within(dialog).queryByLabelText('Required')).toBeNull()
      expect(within(dialog).queryByLabelText('Unique values')).toBeNull()
      expect(within(dialog).queryByLabelText('Default value')).toBeNull()
    }
  })

  it('supports adding, editing color, and removing select options in singleSelect', async () => {
    const onSubmit = vi.fn()
    renderFieldModal({ mode: 'create', onSubmit })

    const dialog = screen.getByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('Field name'), { target: { value: 'Status' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Single select' }))

    const newOptInput = within(dialog).getByLabelText('New option name')
    fireEvent.click(within(dialog).getByRole('button', { name: /New option color/ }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Green' }))
    fireEvent.change(newOptInput, { target: { value: 'Done' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Add' }))

    fireEvent.change(newOptInput, { target: { value: 'In Progress' } })
    fireEvent.keyDown(newOptInput, { key: 'Enter' })

    fireEvent.change(newOptInput, { target: { value: 'Temp' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Add' }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Remove Temp' }))

    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))

    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledTimes(1)
    })
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'Status',
      type: 'singleSelect',
      description: '',
      options: {
        options: [
          { name: 'Done', color: '#178740' },
          { name: 'In Progress', color: '#b36010' },
        ],
      },
      required: false,
      unique: false,
    })
  })

  it('preserves unsaved edits and remaps the default when saved options are merged', async () => {
    const source = { id: 'opt1111111', name: 'Open', color: '#2457e6' }
    const target = { id: 'opt2222222', name: 'Closed', color: '#15803d' }
    const options = { options: [source, target] }
    const merged = { options: [target] }
    const onMerge = vi.fn(async () => merged)
    const onSubmit = vi.fn()
    renderFieldModal({
      mode: 'edit',
      initialField: {
        id: 'fld-1',
        name: 'Stage',
        type: 'singleSelect',
        options,
        defaultValue: source.id,
      },
      onMerge,
      onSubmit,
    })

    const dialog = within(screen.getByRole('dialog'))
    fireEvent.change(dialog.getByLabelText('Field name'), { target: { value: 'Status' } })
    fireEvent.change(dialog.getByLabelText('Option 2 name'), { target: { value: 'Done' } })
    fireEvent.click(dialog.getByRole('button', { name: 'Merge options…' }))
    fireEvent.click(dialog.getByRole('checkbox', { name: 'Open' }))
    fireEvent.change(dialog.getByLabelText('Target option'), { target: { value: target.id } })
    fireEvent.click(dialog.getByRole('button', { name: 'Merge' }))
    await waitFor(() =>
      expect((dialog.getByLabelText('Default value') as HTMLSelectElement).value).toBe(target.id),
    )
    expect(onMerge).toHaveBeenCalledWith([source.id], target.id, options)

    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))
    expect(onSubmit).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'Status',
        options: { options: [{ ...target, name: 'Done' }] },
        expectedOptions: merged,
        defaultValue: target.id,
      }),
    )
  })

  it('keeps the merged options when the table is read again while the modal is open', async () => {
    const source = { id: 'opt1111111', name: 'Triage', color: '#2457e6' }
    const target = { id: 'opt2222222', name: 'Backlog', color: '#15803d' }
    const options = { options: [target, source] }
    const merged = { options: [target] }
    const onMerge = vi.fn(async () => merged)
    const onSubmit = vi.fn()
    const initialField = { id: 'fld-1', name: 'Stage', type: 'singleSelect', options }
    const { rerender } = renderFieldModal({
      mode: 'edit',
      initialField,
      fields: [{ id: initialField.id, name: initialField.name }],
      onMerge,
      onSubmit,
    })

    const dialog = within(screen.getByRole('dialog'))
    fireEvent.click(dialog.getByRole('button', { name: 'Merge options…' }))
    fireEvent.click(dialog.getByRole('checkbox', { name: 'Triage' }))
    fireEvent.change(dialog.getByLabelText('Target option'), { target: { value: target.id } })
    fireEvent.click(dialog.getByRole('button', { name: 'Merge' }))
    await waitFor(() => expect(onMerge).toHaveBeenCalled())
    await waitFor(() => expect(dialog.queryByLabelText('Target option')).toBeNull())

    // The merge refreshes the table, so the page hands the modal a new fields
    // array. That must not throw away the merge the modal has just seen.
    rerender(
      <I18nProvider>
        <FieldModal
          open
          mode="edit"
          initialField={initialField}
          fields={[{ id: initialField.id, name: initialField.name }]}
          onMerge={onMerge}
          onClose={vi.fn()}
          onSubmit={onSubmit}
        />
      </I18nProvider>,
    )

    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))
    expect(onSubmit).toHaveBeenCalledWith(
      expect.objectContaining({ options: merged, expectedOptions: merged }),
    )
  })

  it('sends clearDefault: true in edit mode when an existing default is cleared', async () => {
    const onSubmit = vi.fn()
    const options = {
      options: [
        { id: 'opt1111111', name: 'Open', color: '#2457e6' },
        { id: 'opt2222222', name: 'Closed', color: '#15803d' },
      ],
    }
    const { rerender } = renderFieldModal({
      mode: 'edit',
      initialField: {
        id: 'fld-1',
        name: 'Stage',
        type: 'singleSelect',
        description: 'Workflow stage',
        options,
        required: true,
        unique: false,
        defaultValue: 'opt1111111',
      },
      onSubmit,
    })

    const dialog = screen.getByRole('dialog')
    // Type picker is hidden in edit mode
    expect(within(dialog).queryByRole('searchbox')).toBeNull()

    const defaultSelect = within(dialog).getByLabelText('Default value') as HTMLSelectElement
    expect(defaultSelect.value).toBe('opt1111111')

    // Keep existing default first -> no clearDefault
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledTimes(1)
    })
    expect(onSubmit).toHaveBeenLastCalledWith({
      name: 'Stage',
      type: 'singleSelect',
      description: 'Workflow stage',
      options,
      expectedOptions: options,
      required: true,
      unique: false,
      defaultValue: 'opt1111111',
    })

    // Clear existing default -> sends clearDefault: true
    fireEvent.change(defaultSelect, { target: { value: '' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledTimes(2)
    })
    expect(onSubmit).toHaveBeenLastCalledWith({
      name: 'Stage',
      type: 'singleSelect',
      description: 'Workflow stage',
      options,
      expectedOptions: options,
      required: true,
      unique: false,
      clearDefault: true,
    })

    // Also verify clearing a boolean `false` default on checkbox sends clearDefault: true.
    // The page mounts a new dialog for each field it opens, which the key stands for.
    onSubmit.mockClear()
    rerender(
      <I18nProvider>
        <FieldModal
          key="fld-2"
          open={true}
          mode="edit"
          initialField={{
            id: 'fld-2',
            name: 'Archived',
            type: 'checkbox',
            defaultValue: false,
          }}
          onClose={vi.fn()}
          onSubmit={onSubmit}
        />
      </I18nProvider>,
    )

    const remounted = within(screen.getByRole('dialog'))
    const checkboxDefault = remounted.getByLabelText('Default value') as HTMLSelectElement
    expect(checkboxDefault.value).toBe('false')
    fireEvent.change(checkboxDefault, { target: { value: '' } })
    fireEvent.click(remounted.getByRole('button', { name: 'Save' }))
    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledTimes(1)
    })
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'Archived',
      type: 'checkbox',
      description: '',
      required: false,
      unique: false,
      clearDefault: true,
    })
  })

  it('configures a link field with a target table, cardinality and delete policy', async () => {
    const onSubmit = vi.fn()
    renderFieldModal({
      mode: 'create',
      tables: [
        { id: 't1', name: 'Tasks' },
        { id: 't2', name: 'People' },
      ],
      tableId: 't1',
      onSubmit,
    })

    const dialog = screen.getByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('Field name'), { target: { value: 'Owners' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Linked records' }))

    // A link is required-able, but never unique and never has a default value.
    expect(within(dialog).getByLabelText('Required')).toBeTruthy()
    expect(within(dialog).queryByLabelText('Unique values')).toBeNull()
    expect(within(dialog).queryByLabelText('Default value')).toBeNull()

    // The server refuses a link without a table; the form asks for one first.
    const target = within(dialog).getByLabelText('Target table') as HTMLSelectElement
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
    expect(target.validity.valueMissing).toBe(true)
    expect(onSubmit).not.toHaveBeenCalled()

    // The field's own table is a target too, and says so.
    expect(within(target).getByRole('option', { name: 'Tasks (this table)' })).toBeTruthy()
    fireEvent.change(target, { target: { value: 't2' } })
    fireEvent.change(within(dialog).getByLabelText('Cardinality'), {
      target: { value: 'oneToMany' },
    })
    fireEvent.change(within(dialog).getByLabelText('When a linked record is deleted'), {
      target: { value: 'blockDelete' },
    })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'Owners',
      type: 'link',
      description: '',
      options: { targetTableId: 't2', relation: 'oneToMany', deleteBehavior: 'blockDelete' },
      required: false,
      unique: false,
    })
  })

  it('sends the server defaults for a link and targets the only table of a base', async () => {
    const onSubmit = vi.fn()
    renderFieldModal({
      mode: 'create',
      tables: [{ id: 't1', name: 'Only' }],
      tableId: 't1',
      onSubmit,
    })

    const dialog = screen.getByRole('dialog')
    fireEvent.change(within(dialog).getByLabelText('Field name'), { target: { value: 'Related' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Linked records' }))
    expect((within(dialog).getByLabelText('Target table') as HTMLSelectElement).value).toBe('t1')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'Related',
      type: 'link',
      description: '',
      options: {
        targetTableId: 't1',
        relation: 'manyToMany',
        deleteBehavior: 'clearReference',
      },
      required: false,
      unique: false,
    })
  })

  it('reads a stored link configuration and sends back what changed', async () => {
    const onSubmit = vi.fn()
    renderFieldModal({
      mode: 'edit',
      initialField: {
        id: 'f1',
        name: 'Owners',
        type: 'link',
        required: true,
        options: { targetTableId: 't2', relation: 'oneToMany', deleteBehavior: 'blockDelete' },
      },
      tables: [
        { id: 't1', name: 'Tasks' },
        { id: 't2', name: 'People' },
      ],
      tableId: 't1',
      onSubmit,
    })

    const dialog = screen.getByRole('dialog')
    expect((within(dialog).getByLabelText('Target table') as HTMLSelectElement).value).toBe('t2')
    expect((within(dialog).getByLabelText('Cardinality') as HTMLSelectElement).value).toBe(
      'oneToMany',
    )
    expect(
      (within(dialog).getByLabelText('When a linked record is deleted') as HTMLSelectElement).value,
    ).toBe('blockDelete')
    expect(within(dialog).queryByLabelText('Default value')).toBeNull()

    fireEvent.change(within(dialog).getByLabelText('Cardinality'), {
      target: { value: 'manyToMany' },
    })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'Owners',
      type: 'link',
      description: '',
      options: { targetTableId: 't2', relation: 'manyToMany', deleteBehavior: 'blockDelete' },
      required: true,
      unique: false,
    })
  })
})
