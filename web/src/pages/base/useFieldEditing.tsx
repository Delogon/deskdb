import { type GridColumn, type GridUser, getSelectOptions, type SelectOption } from '@deskdb/grid'
import { useQueryClient } from '@tanstack/react-query'
import { lazy, Suspense, useCallback, useMemo, useState } from 'react'
import type { FieldConversionSpec } from '../../components/FieldConversion'
import { FieldHeaderMenu, type FieldHeaderMenuField } from '../../components/FieldHeaderMenu'
import type { FieldModalSubmit } from '../../components/FieldModal'
import { FieldTrashDialog } from '../../components/FieldTrashDialog'
import { useToast } from '../../components/Toast'
import { describe as describeError } from '../../lib/api/errors'
import {
  type Field,
  type TableSummary,
  tableOptions,
  useAddSelectOption,
  useChangeField,
  useCreateField,
  useDuplicateField,
  useFieldConversion,
  useFieldImpact,
  useMergeSelectOptions,
  type View,
} from '../../lib/api/queries'
import { fieldOptions } from '../../lib/fieldTypes'
import { useI18n } from '../../lib/i18n'
import { selectColorFor } from '../../lib/selectColors'
import type { ViewConfig } from '../../lib/viewConfig'

// The field dialog loads on first use: most visits to a table never open it.
const FieldModal = lazy(() =>
  import('../../components/FieldModal').then((module) => ({ default: module.FieldModal })),
)

const FieldTypeHint = lazy(() => import('../../components/FieldTypeHint'))

/**
 * Everything the page does to the table's fields: the header menu, the add
 * and edit dialog, trashing and duplicating a field, converting its type, and
 * adding a select option from a cell. `dialogs` is what to render once.
 */
export function useFieldEditing({
  tableId,
  fields,
  tables,
  users,
  view,
  canEditSchema,
  canManageOptions,
  saving,
  orderedFields,
  visibleColumns,
  updateConfig,
}: {
  tableId: string | undefined
  fields: readonly Field[] | null | undefined
  tables: readonly TableSummary[] | null | undefined
  users: readonly GridUser[] | undefined
  view: View | undefined
  canEditSchema: boolean
  canManageOptions: boolean
  /** A view write is under way. */
  saving: boolean
  orderedFields: readonly Field[]
  /** The columns in view, in order: the header menu moves one of them. */
  visibleColumns: readonly GridColumn[]
  updateConfig: (edit: (config: ViewConfig) => ViewConfig) => Promise<void> | undefined
}) {
  const { t } = useI18n()
  const { notify } = useToast()
  const queryClient = useQueryClient()
  const owner = tableId ?? ''
  const createField = useCreateField(owner)
  const changeField = useChangeField(owner)
  const duplicateField = useDuplicateField(owner)
  const addSelectOption = useAddSelectOption(owner)
  const mergeSelectOptions = useMergeSelectOptions(owner)
  const fieldConversion = useFieldConversion(owner)

  const [modal, setModal] = useState<
    { mode: 'create' } | { mode: 'edit'; field: Field; suggested?: FieldConversionSpec } | null
  >(null)
  const [headerMenu, setHeaderMenu] = useState<{
    field: FieldHeaderMenuField
    anchorRect: DOMRect
  } | null>(null)
  // The field whose trash confirmation is open, if any.
  const [trashRequest, setTrashRequest] = useState<FieldHeaderMenuField | null>(null)

  const editingField = modal?.mode === 'edit' ? modal.field : undefined
  const editingImpact = useFieldImpact(editingField?.id)
  const initialField = useMemo(
    () => (editingField ? { ...editingField, options: fieldOptions(editingField) } : undefined),
    [editingField],
  )
  const lookupLinks = useMemo(
    () =>
      (fields ?? []).flatMap((field) =>
        field.type === 'link' && field.link
          ? [{ id: field.id, name: field.name, targetTableId: field.link.targetTableId }]
          : [],
      ),
    [fields],
  )
  const loadLookupFields = useCallback(
    async (id: string) => (await queryClient.ensureQueryData(tableOptions(id))).fields ?? [],
    [queryClient],
  )

  const createSelectOption = async (
    fieldId: string,
    name: string,
  ): Promise<SelectOption | null> => {
    const field = fields?.find((item) => item.id === fieldId)
    if (!canManageOptions || !field || field.readOnly) return null
    const options = getSelectOptions(field.options)
    try {
      const updated = await addSelectOption.mutateAsync({
        fieldId,
        name,
        color: selectColorFor(options.length),
      })
      return getSelectOptions(updated.options).at(-1) ?? null
    } catch (err) {
      notify(describeError(err), 'error')
      return null
    }
  }

  const mergeOptions = async (
    sourceOptionIds: string[],
    targetOptionId: string,
    expectedOptions: Record<string, unknown> | undefined,
  ): Promise<Record<string, unknown>> => {
    if (!editingField || !canManageOptions) throw new Error(t.optionsMergeFailed)
    try {
      const updated = await mergeSelectOptions.mutateAsync({
        fieldId: editingField.id,
        sourceOptionIds,
        targetOptionId,
        expectedOptions,
      })
      notify(t.optionsMerged)
      return updated.options as Record<string, unknown>
    } catch (err) {
      notify(describeError(err), 'error')
      throw err
    }
  }

  const reorderColumns = (orderedVisibleIds: string[]) => {
    const visible = new Set(orderedVisibleIds)
    const hiddenTail = orderedFields.filter((field) => !visible.has(field.id)).map(({ id }) => id)
    updateConfig((config) => ({
      ...config,
      columns: { ...config.columns, order: [...orderedVisibleIds, ...hiddenTail] },
    }))
  }
  const canReorderColumns = Boolean(view && !view.locked && !saving)

  // Moving a column from its menu is the single-pointer alternative to dragging.
  const headerIndex = visibleColumns.findIndex((column) => column.id === headerMenu?.field.id)
  const canMoveHeader = (delta: -1 | 1) =>
    canReorderColumns &&
    headerIndex >= 0 &&
    headerIndex + delta >= 0 &&
    headerIndex + delta < visibleColumns.length
  const moveHeader = (delta: -1 | 1) => () => {
    const ids = visibleColumns.map((column) => column.id)
    const [moved] = ids.splice(headerIndex, 1)
    if (!moved) return
    ids.splice(headerIndex + delta, 0, moved)
    reorderColumns(ids)
  }

  const openHeaderMenu = useCallback((column: GridColumn, anchorRect: DOMRect) => {
    setHeaderMenu({
      field: {
        id: column.id,
        name: column.name,
        type: column.type,
        description: column.description,
        required: column.required,
        unique: column.unique,
        isPrimary: column.isPrimary,
        readOnly: column.readOnly,
        converting: column.converting ? { label: column.converting.label } : undefined,
      },
      anchorRect,
    })
  }, [])

  const confirmTrash = () => {
    if (!trashRequest) return
    changeField.remove.mutate(trashRequest.id, {
      onSuccess: () => {
        setTrashRequest(null)
        notify(t.fieldTrashed, 'info')
      },
      onError: (err) => notify(describeError(err), 'error'),
    })
  }

  const submit = async (payload: FieldModalSubmit) => {
    if (!tableId || !modal) return
    try {
      if (modal.mode === 'create') {
        await createField.mutateAsync({
          name: payload.name,
          type: payload.type,
          description: payload.description || undefined,
          options: payload.options,
          required: payload.required || undefined,
          unique: payload.unique || undefined,
          defaultValue: payload.defaultValue,
        })
        setModal(null)
        notify(t.fieldAdded)
      } else {
        await changeField.change.mutateAsync({
          fieldId: modal.field.id,
          name: payload.name,
          description: payload.description,
          options: payload.options,
          expectedOptions: payload.expectedOptions,
          required: payload.required,
          unique: payload.unique,
          defaultValue: payload.defaultValue,
          clearDefault: payload.clearDefault,
        })
        setModal(null)
        notify(t.fieldUpdated)
      }
    } catch {
      // Displayed via mutation error.
    }
  }

  const dialogs = (
    <>
      <FieldHeaderMenu
        field={headerMenu?.field ?? null}
        anchorRect={headerMenu?.anchorRect ?? null}
        onClose={() => setHeaderMenu(null)}
        hint={
          canEditSchema && tableId && /^(text|longText)$/.test(headerMenu?.field.type ?? '') ? (
            <Suspense fallback={null}>
              <FieldTypeHint
                tableId={tableId}
                fieldId={headerMenu?.field.id ?? ''}
                onReview={(suggested) => {
                  const field = fields?.find((f) => f.id === headerMenu?.field.id)
                  setHeaderMenu(null)
                  if (field) setModal({ mode: 'edit', field, suggested })
                }}
              />
            </Suspense>
          ) : null
        }
        onEdit={
          canEditSchema
            ? (menuField) => {
                const full = fields?.find((f) => f.id === menuField.id)
                if (full) setModal({ mode: 'edit', field: full })
              }
            : undefined
        }
        onDuplicate={
          canEditSchema
            ? (field) =>
                duplicateField.mutate(
                  { fieldId: field.id, copyValues: true },
                  {
                    onSuccess: () => notify(t.fieldDuplicated),
                    onError: (err) => notify(describeError(err), 'error'),
                  },
                )
            : undefined
        }
        onHide={
          view?.locked
            ? undefined
            : (field) =>
                updateConfig((config) => ({
                  ...config,
                  columns: {
                    ...config.columns,
                    hidden: [...new Set([...(config.columns?.hidden ?? []), field.id])],
                  },
                }))
        }
        // Trashing a field asks first and shows what depends on it: a field that
        // is read cannot be trashed (docs/DEPENDENCIES.md §3).
        onTrash={canEditSchema ? setTrashRequest : undefined}
        onCancelConversion={
          canEditSchema
            ? (field) =>
                fieldConversion.cancel.mutate(field.id, {
                  onSuccess: () => notify(t.fieldConversionCancelled, 'info'),
                  onError: (err) => notify(describeError(err), 'error'),
                })
            : undefined
        }
        onMoveLeft={canMoveHeader(-1) ? moveHeader(-1) : undefined}
        onMoveRight={canMoveHeader(1) ? moveHeader(1) : undefined}
      />

      {/* The dialog is remounted for each field it opens on. */}
      <Suspense fallback={null}>
        <FieldModal
          key={editingField?.id ?? modal?.mode ?? 'closed'}
          open={modal !== null}
          mode={modal?.mode ?? 'create'}
          initialField={initialField}
          suggested={modal?.mode === 'edit' ? modal.suggested : undefined}
          linkFields={lookupLinks}
          loadTargetFields={loadLookupFields}
          onMerge={editingField && canManageOptions ? mergeOptions : undefined}
          merging={mergeSelectOptions.isPending}
          conversion={
            editingField && canManageOptions
              ? {
                  preview: (spec) =>
                    fieldConversion.preview.mutateAsync({ fieldId: editingField.id, ...spec }),
                  confirm: async (spec, token) => {
                    const started = await fieldConversion.confirm.mutateAsync({
                      fieldId: editingField.id,
                      ...spec,
                      token,
                    })
                    setModal((current) =>
                      current?.mode === 'edit' && current.field.id === editingField.id
                        ? null
                        : current,
                    )
                    notify(started.conversion ? t.fieldConversionStarted : t.fieldUpdated)
                  },
                }
              : undefined
          }
          users={users}
          fields={fields ?? undefined}
          tables={tables ?? undefined}
          tableId={tableId}
          dependencyPreview={editingField ? editingImpact : undefined}
          pending={createField.isPending || changeField.change.isPending}
          error={
            modal?.mode === 'edit'
              ? changeField.change.error
                ? describeError(changeField.change.error)
                : null
              : createField.error
                ? describeError(createField.error)
                : null
          }
          onClose={() => setModal(null)}
          onSubmit={submit}
        />
      </Suspense>

      <FieldTrashDialog
        field={trashRequest}
        pending={changeField.remove.isPending}
        onClose={() => setTrashRequest(null)}
        onConfirm={confirmTrash}
      />
    </>
  )

  return {
    dialogs,
    modalOpen: modal !== null,
    openCreate: () => setModal({ mode: 'create' }),
    openHeaderMenu,
    createSelectOption,
    reorderColumns,
    canReorderColumns,
  }
}
