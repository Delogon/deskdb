import { ArrowDown, ArrowUp, Check, GripVertical, Plus, Trash2 } from 'lucide-react'
import { type DragEvent, type KeyboardEvent, useId, useMemo, useRef, useState } from 'react'
import { fill, useI18n } from '../lib/i18n'
import {
  DEFAULT_SELECT_COLOR,
  SELECT_COLORS,
  selectColorAfter,
  selectColorName,
} from '../lib/selectColors'

export interface SelectOptionDraft {
  key: string
  id?: string
  name: string
  color: string
}

export interface SelectOptionManagerProps {
  options: readonly SelectOptionDraft[]
  onChange: (next: SelectOptionDraft[]) => void
  /**
   * Enables merging saved options. It is only offered when options carry
   * server ids, because merging rewrites the records that use them.
   */
  onMerge?: (sourceOptionIds: string[], targetOptionId: string) => Promise<void> | void
  merging?: boolean
  saving?: boolean
}

type OpenPalette = { kind: 'row'; index: number } | { kind: 'new' } | null

interface ColorPaletteGridProps {
  label: string
  selectedHex: string
  onSelect: (hex: string) => void
  onClose: () => void
}

function ColorPaletteGrid({ label, selectedHex, onSelect, onClose }: ColorPaletteGridProps) {
  const { locale } = useI18n()
  return (
    <fieldset
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          e.stopPropagation()
          onClose()
        }
      }}
      // The palette is a grid of buttons; the border makes it read as a popover.
      aria-label={label}
      className="grid w-fit grid-cols-8 gap-1.5 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface-elevated)] p-2 shadow-sm"
    >
      <legend className="sr-only">{label}</legend>
      {SELECT_COLORS.map((swatch) => {
        const selected = swatch.hex.toLowerCase() === selectedHex.toLowerCase()
        const colorName = locale === 'de' ? swatch.de : swatch.en
        return (
          <button
            key={swatch.hex}
            type="button"
            aria-label={colorName}
            aria-pressed={selected}
            title={colorName}
            onClick={() => onSelect(swatch.hex)}
            className={`flex h-6 w-6 items-center justify-center rounded-full border transition-transform hover:scale-110 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] ${
              selected
                ? 'border-[var(--db-text)] ring-2 ring-[var(--db-accent)] ring-offset-1 ring-offset-[var(--db-surface-elevated)]'
                : 'border-black/15'
            }`}
            style={{ backgroundColor: swatch.hex }}
          >
            {selected ? (
              <Check aria-hidden="true" className="h-3 w-3 text-white drop-shadow" />
            ) : null}
          </button>
        )
      })}
    </fieldset>
  )
}

export function SelectOptionManager({
  options,
  onChange,
  onMerge,
  merging = false,
  saving = false,
}: SelectOptionManagerProps) {
  const { t, locale } = useI18n()
  const newOptionInputId = useId()
  const mergeTargetSelectId = useId()
  const draftCounter = useRef(0)

  const [newName, setNewName] = useState('')
  const [duplicateName, setDuplicateName] = useState(false)
  const [newColor, setNewColor] = useState<string>(DEFAULT_SELECT_COLOR)
  const [openPalette, setOpenPalette] = useState<OpenPalette>(null)
  const [dragIndex, setDragIndex] = useState<number | null>(null)
  const [dragOverIndex, setDragOverIndex] = useState<number | null>(null)

  const [mergeOpen, setMergeOpen] = useState(false)
  const [mergeSourceIds, setMergeSourceIds] = useState<string[]>([])
  const [mergeTargetId, setMergeTargetId] = useState('')

  const persistedOptions = useMemo(
    () =>
      options.filter((opt): opt is SelectOptionDraft & { id: string } =>
        Boolean(opt.id && opt.id.trim().length > 0),
      ),
    [options],
  )

  const canMerge = Boolean(onMerge) && persistedOptions.length >= 2

  const persistedIdSet = useMemo(
    () => new Set(persistedOptions.map((opt) => opt.id)),
    [persistedOptions],
  )

  const validSourceIds = useMemo(
    () => mergeSourceIds.filter((id) => persistedIdSet.has(id)),
    [mergeSourceIds, persistedIdSet],
  )

  const sourceIdSet = useMemo(() => new Set(validSourceIds), [validSourceIds])

  const availableTargets = useMemo(
    () => persistedOptions.filter((opt) => !sourceIdSet.has(opt.id)),
    [persistedOptions, sourceIdSet],
  )

  const effectiveTargetOption = useMemo(
    () => availableTargets.find((opt) => opt.id === mergeTargetId) ?? null,
    [availableTargets, mergeTargetId],
  )

  const resetMergeState = () => {
    setMergeSourceIds([])
    setMergeTargetId('')
    setMergeOpen(false)
  }

  const handleAdd = () => {
    const trimmed = newName.trim()
    if (!trimmed) return

    if (options.some((opt) => opt.name.trim().toLowerCase() === trimmed.toLowerCase())) {
      setDuplicateName(true)
      return
    }

    draftCounter.current += 1
    onChange([...options, { key: `draft-${draftCounter.current}`, name: trimmed, color: newColor }])
    setDuplicateName(false)
    setNewName('')
    setNewColor(selectColorAfter(newColor, options.length + 1))
    setOpenPalette(null)
  }

  const handleNewInputKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter') {
      e.preventDefault()
      handleAdd()
    }
  }

  const handleRename = (index: number, nextName: string) => {
    onChange(options.map((opt, idx) => (idx === index ? { ...opt, name: nextName } : opt)))
  }

  const handleRecolor = (index: number, nextColor: string) => {
    onChange(options.map((opt, idx) => (idx === index ? { ...opt, color: nextColor } : opt)))
    setOpenPalette(null)
  }

  const moveOption = (fromIndex: number, toIndex: number) => {
    if (
      fromIndex === toIndex ||
      fromIndex < 0 ||
      toIndex < 0 ||
      fromIndex >= options.length ||
      toIndex >= options.length
    ) {
      return
    }
    const next = [...options]
    const [moved] = next.splice(fromIndex, 1)
    if (!moved) return
    next.splice(toIndex, 0, moved)
    setOpenPalette(null)
    onChange(next)
  }

  const handleDelete = (index: number) => {
    const removed = options[index]
    setOpenPalette(null)
    if (removed?.id) {
      setMergeSourceIds((prev) => prev.filter((id) => id !== removed.id))
      if (mergeTargetId === removed.id) {
        setMergeTargetId('')
      }
    }
    onChange(options.filter((_, idx) => idx !== index))
  }

  const handleRowDragStart = (e: DragEvent<HTMLSpanElement>, index: number) => {
    if (merging || saving) {
      e.preventDefault()
      return
    }
    setDragIndex(index)
    if (e.dataTransfer) {
      e.dataTransfer.effectAllowed = 'move'
      e.dataTransfer.setData('text/plain', '')
    }
  }

  const handleRowDragOver = (e: DragEvent<HTMLLIElement>, index: number) => {
    if (dragIndex === null) return
    e.preventDefault()
    if (e.dataTransfer) {
      e.dataTransfer.dropEffect = 'move'
    }
    if (dragOverIndex !== index) {
      setDragOverIndex(index)
    }
  }

  const handleRowDrop = (e: DragEvent<HTMLLIElement>, targetIndex: number) => {
    e.preventDefault()
    const fromIndex = dragIndex
    setDragIndex(null)
    setDragOverIndex(null)
    if (fromIndex !== null) {
      moveOption(fromIndex, targetIndex)
    }
  }

  const toggleMergeSource = (optionId: string) => {
    setMergeSourceIds((prev) =>
      prev.includes(optionId) ? prev.filter((id) => id !== optionId) : [...prev, optionId],
    )
    if (mergeTargetId === optionId) setMergeTargetId('')
  }

  const handleConfirmMerge = async () => {
    if (!onMerge || validSourceIds.length === 0 || !effectiveTargetOption || merging || saving) {
      return
    }
    try {
      await onMerge(validSourceIds, effectiveTargetOption.id)
      resetMergeState()
    } catch {
      // Keep the merge panel open if the caller fails so the user can retry or adjust selection.
    }
  }

  const optionLabel = (name: string) => name.trim() || t.selectOptionUntitled

  return (
    <fieldset disabled={merging || saving} className="min-w-0 space-y-3">
      {options.length > 0 ? (
        <ul className="space-y-2" aria-label={t.selectOptionsTitle}>
          {options.map((opt, idx) => {
            const label = optionLabel(opt.name)
            const isPaletteOpen = openPalette?.kind === 'row' && openPalette.index === idx
            const isDropTarget = dragOverIndex === idx && dragIndex !== idx

            return (
              <li
                key={opt.key}
                onDragOver={(e) => handleRowDragOver(e, idx)}
                onDragLeave={() => {
                  if (dragOverIndex === idx) setDragOverIndex(null)
                }}
                onDrop={(e) => handleRowDrop(e, idx)}
                onDragEnd={() => {
                  setDragIndex(null)
                  setDragOverIndex(null)
                }}
                className={`space-y-2 rounded-lg border bg-[var(--db-surface)] p-1.5 transition-colors ${
                  isDropTarget
                    ? 'border-[var(--db-accent)] bg-[var(--db-accent-soft)]'
                    : 'border-[var(--db-border-subtle)]'
                }`}
              >
                <div className="flex items-center gap-1.5">
                  <span
                    aria-hidden="true"
                    data-option-drag-handle
                    draggable
                    onDragStart={(e) => handleRowDragStart(e, idx)}
                    className="inline-flex h-7 w-5 shrink-0 cursor-grab items-center justify-center text-[var(--db-text-muted)] active:cursor-grabbing"
                  >
                    <GripVertical className="h-3.5 w-3.5" />
                  </span>

                  <button
                    type="button"
                    onClick={() =>
                      setOpenPalette((cur) =>
                        cur?.kind === 'row' && cur.index === idx
                          ? null
                          : { kind: 'row', index: idx },
                      )
                    }
                    aria-label={fill(t.selectOptionColorFor, {
                      name: label,
                      color: opt.color ? selectColorName(opt.color, locale) : t.selectOptionNoColor,
                    })}
                    aria-expanded={isPaletteOpen}
                    className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md border border-[var(--db-border)] bg-[var(--db-surface-subtle)] transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
                  >
                    <span
                      aria-hidden="true"
                      className="h-3.5 w-3.5 rounded-full border border-black/15"
                      style={{ backgroundColor: opt.color }}
                    />
                  </button>

                  <input
                    type="text"
                    maxLength={100}
                    aria-label={fill(t.selectOptionNameLabel, { index: idx + 1 })}
                    value={opt.name}
                    onChange={(e) => handleRename(idx, e.target.value)}
                    placeholder={t.selectOptionName}
                    className="min-w-0 flex-1 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1 text-xs text-[var(--db-text)] placeholder:text-[var(--db-text-muted)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
                  />

                  <div className="flex shrink-0 items-center gap-0.5">
                    <button
                      type="button"
                      disabled={idx === 0}
                      onClick={() => moveOption(idx, idx - 1)}
                      aria-label={fill(t.selectOptionMoveUp, { name: label })}
                      className="inline-flex h-7 w-7 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] disabled:pointer-events-none disabled:opacity-35 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
                    >
                      <ArrowUp aria-hidden="true" className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      disabled={idx === options.length - 1}
                      onClick={() => moveOption(idx, idx + 1)}
                      aria-label={fill(t.selectOptionMoveDown, { name: label })}
                      className="inline-flex h-7 w-7 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] disabled:pointer-events-none disabled:opacity-35 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
                    >
                      <ArrowDown aria-hidden="true" className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      onClick={() => handleDelete(idx)}
                      aria-label={fill(t.selectOptionRemove, { name: label })}
                      className="inline-flex h-7 w-7 items-center justify-center rounded-md text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-danger)]"
                    >
                      <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>

                {isPaletteOpen ? (
                  <div className="pl-6">
                    <ColorPaletteGrid
                      label={fill(t.selectOptionPaletteFor, { name: label })}
                      selectedHex={opt.color}
                      onSelect={(hex) => handleRecolor(idx, hex)}
                      onClose={() => setOpenPalette(null)}
                    />
                  </div>
                ) : null}
              </li>
            )
          })}
        </ul>
      ) : (
        <p className="text-xs text-[var(--db-text-muted)]">{t.selectOptionsNoneYet}</p>
      )}

      {/* Add new option row */}
      <div className="space-y-2">
        <div className="flex items-center gap-1.5">
          <button
            type="button"
            onClick={() => setOpenPalette((cur) => (cur?.kind === 'new' ? null : { kind: 'new' }))}
            aria-label={fill(t.selectOptionNewColor, {
              color: selectColorName(newColor, locale),
            })}
            aria-expanded={openPalette?.kind === 'new'}
            className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
          >
            <span
              aria-hidden="true"
              className="h-4 w-4 rounded-full border border-black/15"
              style={{ backgroundColor: newColor }}
            />
          </button>

          <label htmlFor={newOptionInputId} className="sr-only">
            {t.selectOptionNewName}
          </label>
          <input
            id={newOptionInputId}
            type="text"
            maxLength={100}
            value={newName}
            onChange={(e) => {
              setNewName(e.target.value)
              setDuplicateName(false)
            }}
            onKeyDown={handleNewInputKeyDown}
            placeholder={t.selectOptionAddPlaceholder}
            className="min-w-0 flex-1 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1.5 text-xs text-[var(--db-text)] placeholder:text-[var(--db-text-muted)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
          />

          <button
            type="button"
            onClick={handleAdd}
            disabled={!newName.trim()}
            className="inline-flex shrink-0 items-center gap-1 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1.5 text-xs font-medium text-[var(--db-text)] transition-colors hover:bg-[var(--db-surface-hover)] disabled:pointer-events-none disabled:opacity-45 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
          >
            <Plus aria-hidden="true" className="h-3.5 w-3.5" />
            <span>{t.selectOptionAdd}</span>
          </button>
        </div>

        {duplicateName ? (
          <p role="alert" className="text-xs text-[var(--db-danger)]">
            {t.selectOptionDuplicate}
          </p>
        ) : null}
        {openPalette?.kind === 'new' ? (
          <ColorPaletteGrid
            label={t.selectOptionNewPalette}
            selectedHex={newColor}
            onSelect={(hex) => {
              setNewColor(hex)
              setOpenPalette(null)
            }}
            onClose={() => setOpenPalette(null)}
          />
        ) : null}
      </div>

      {/* Atomic merge workflow for saved options */}
      {canMerge ? (
        <div className="space-y-2 border-t border-[var(--db-border-subtle)] pt-2.5">
          <button
            type="button"
            aria-expanded={mergeOpen}
            onClick={() => setMergeOpen((prev) => !prev)}
            className="inline-flex items-center rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1 text-xs font-medium text-[var(--db-text)] transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
          >
            {t.selectOptionMergeOpen}
          </button>

          {mergeOpen ? (
            <div className="space-y-3 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
              <fieldset className="space-y-1.5">
                <legend className="text-xs font-medium text-[var(--db-text)]">
                  {t.selectOptionMergeSources}
                </legend>
                <div className="space-y-1 pt-1">
                  {persistedOptions.map((opt) => {
                    const checked = sourceIdSet.has(opt.id)
                    return (
                      <label
                        key={opt.id}
                        className="flex cursor-pointer items-center gap-2 rounded-md px-1.5 py-1 text-xs text-[var(--db-text)] hover:bg-[var(--db-surface-hover)]"
                      >
                        <input
                          type="checkbox"
                          checked={checked}
                          disabled={merging}
                          onChange={() => toggleMergeSource(opt.id)}
                          className="h-3.5 w-3.5 rounded accent-[var(--db-accent)]"
                        />
                        <span
                          aria-hidden="true"
                          className="h-2.5 w-2.5 shrink-0 rounded-full border border-black/15"
                          style={{ backgroundColor: opt.color }}
                        />
                        <span className="truncate">{optionLabel(opt.name)}</span>
                      </label>
                    )
                  })}
                </div>
              </fieldset>

              <div className="space-y-1">
                <label
                  htmlFor={mergeTargetSelectId}
                  className="block text-xs font-medium text-[var(--db-text)]"
                >
                  {t.selectOptionMergeTarget}
                </label>
                <select
                  id={mergeTargetSelectId}
                  value={effectiveTargetOption?.id ?? ''}
                  disabled={merging || availableTargets.length === 0}
                  onChange={(e) => setMergeTargetId(e.target.value)}
                  className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1.5 text-xs text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
                >
                  <option value="">{t.selectOptionMergeTargetPlaceholder}</option>
                  {availableTargets.map((opt) => (
                    <option key={opt.id} value={opt.id}>
                      {optionLabel(opt.name)}
                    </option>
                  ))}
                </select>
              </div>

              {validSourceIds.length > 0 && effectiveTargetOption ? (
                <p
                  role="status"
                  className="rounded-lg border border-[var(--db-warning)]/35 bg-[var(--db-surface)] px-2.5 py-2 text-xs text-[var(--db-text)]"
                >
                  {fill(t.selectOptionMergeSummary, {
                    count: validSourceIds.length,
                    target: optionLabel(effectiveTargetOption.name),
                  })}
                </p>
              ) : null}

              <div className="flex items-center justify-end gap-2">
                <button
                  type="button"
                  disabled={merging}
                  onClick={resetMergeState}
                  className="rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1 text-xs font-medium text-[var(--db-text)] transition-colors hover:bg-[var(--db-surface-hover)] disabled:opacity-45 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
                >
                  {t.cancel}
                </button>
                <button
                  type="button"
                  disabled={merging || validSourceIds.length === 0 || !effectiveTargetOption}
                  onClick={() => void handleConfirmMerge()}
                  className="rounded-lg bg-[var(--db-accent)] px-2.5 py-1 text-xs font-medium text-[var(--db-accent-text)] transition-colors hover:bg-[var(--db-accent-hover)] disabled:pointer-events-none disabled:opacity-45 focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
                >
                  {merging ? t.selectOptionMerging : t.selectOptionMerge}
                </button>
              </div>
            </div>
          ) : null}
        </div>
      ) : null}
    </fieldset>
  )
}
