import { Link, useNavigate } from '@tanstack/react-router'
import { Pencil, Plus, Trash2 } from 'lucide-react'
import { useCallback, useEffect, useId, useMemo, useState } from 'react'
import { AppShell } from '../components/AppShell'
import type { PaletteCommand } from '../components/CommandPalette'
import { Modal } from '../components/Modal'
import { describe as describeError } from '../lib/api/errors'
import {
  type Base,
  useBases,
  useCreateBase,
  useSession,
  useTrashBase,
  useUpdateBase,
} from '../lib/api/queries'
import { useI18n } from '../lib/i18n'
import { useWorkspaceRealtime } from '../lib/realtime-context'

const PRESET_COLORS = ['#2563eb', '#059669', '#d97706', '#dc2626', '#7c3aed', '#0891b2']

export function WorkspacePage() {
  const { t } = useI18n()
  const { session } = useSession()
  const navigate = useNavigate()

  const [selectedWorkspaceId, setSelectedWorkspaceId] = useState<string | undefined>(undefined)
  const workspaceId = selectedWorkspaceId ?? session?.workspaces?.[0]?.id

  useWorkspaceRealtime(workspaceId)

  const bases = useBases(workspaceId)
  const createBase = useCreateBase(workspaceId)
  const updateBase = useUpdateBase(workspaceId)
  const trashBase = useTrashBase(workspaceId)

  const [modalMode, setModalMode] = useState<'closed' | 'create' | 'edit'>('closed')
  const [editingBase, setEditingBase] = useState<Base | null>(null)
  const [name, setName] = useState('')
  const [icon, setIcon] = useState('')
  const [color, setColor] = useState(PRESET_COLORS[0] ?? '#2563eb')

  const nameId = useId()
  const iconId = useId()
  const colorId = useId()

  useEffect(() => {
    document.title = `${t.basesTitle} | ${t.appName}`
  }, [t])

  const openCreate = useCallback(() => {
    setEditingBase(null)
    setName('')
    setIcon('')
    setColor(PRESET_COLORS[0] ?? '#2563eb')
    setModalMode('create')
  }, [])

  const openEdit = (base: Base) => {
    setEditingBase(base)
    setName(base.name)
    setIcon(base.icon)
    setColor(base.color || PRESET_COLORS[0] || '#2563eb')
    setModalMode('edit')
  }

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      if (modalMode === 'create') {
        const created = await createBase.mutateAsync({
          name: name.trim(),
          icon: icon.trim() || undefined,
          color: color || undefined,
        })
        setModalMode('closed')
        await navigate({ to: '/bases/$baseId', params: { baseId: created.id } })
      } else if (modalMode === 'edit' && editingBase) {
        await updateBase.mutateAsync({
          baseId: editingBase.id,
          name: name.trim(),
          icon: icon.trim(),
          color,
        })
        setModalMode('closed')
      }
    } catch {
      // Displayed via mutation error.
    }
  }

  const extraCommands = useMemo<PaletteCommand[]>(
    () => [
      {
        id: 'action:new-base',
        label: t.newBase,
        group: t.basesTitle,
        onSelect: openCreate,
      },
    ],
    [t, openCreate],
  )

  const formError = modalMode === 'create' ? createBase.error : updateBase.error

  return (
    <AppShell
      workspaceId={workspaceId}
      onSelectWorkspace={setSelectedWorkspaceId}
      extraCommands={extraCommands}
    >
      <div className="mx-auto w-full max-w-5xl flex-1 overflow-y-auto px-6 py-8">
        <div className="mb-6 flex items-center justify-between gap-4">
          <h1 className="text-2xl font-semibold tracking-tight">{t.basesTitle}</h1>
          <button
            type="button"
            onClick={openCreate}
            className="inline-flex min-h-9 items-center gap-1.5 rounded-lg bg-[var(--db-accent)] px-3.5 py-2 text-sm font-medium text-[var(--db-accent-text)] transition hover:opacity-95 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            <Plus aria-hidden="true" className="h-4 w-4" />
            {t.newBase}
          </button>
        </div>

        {bases.isPending ? (
          <p className="text-sm text-[var(--db-text-muted)]">{t.loading}</p>
        ) : bases.error ? (
          <div
            role="alert"
            className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-4 py-3 text-sm text-[var(--db-danger)]"
          >
            {describeError(bases.error)}
          </div>
        ) : !bases.data || bases.data.length === 0 ? (
          <div className="rounded-2xl border border-dashed border-[var(--db-border)] bg-[var(--db-surface)] px-6 py-12 text-center">
            <p className="mb-4 text-sm text-[var(--db-text-muted)]">{t.noBases}</p>
            <button
              type="button"
              onClick={openCreate}
              className="inline-flex min-h-9 items-center gap-1.5 rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)]"
            >
              <Plus aria-hidden="true" className="h-4 w-4" />
              {t.newBase}
            </button>
          </div>
        ) : (
          <ul className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
            {bases.data.map((base) => (
              <li
                key={base.id}
                className="group relative flex items-center justify-between gap-3 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)] p-4 transition hover:border-[var(--db-accent)]/60"
              >
                <Link
                  to="/bases/$baseId"
                  params={{ baseId: base.id }}
                  className="flex min-w-0 flex-1 items-center gap-3.5 focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-[var(--db-accent)]"
                >
                  <span
                    aria-hidden="true"
                    className="flex h-11 w-11 shrink-0 items-center justify-center rounded-xl text-lg font-semibold text-white"
                    style={{ backgroundColor: base.color || '#2563eb' }}
                  >
                    {base.icon || base.name.slice(0, 2).toUpperCase()}
                  </span>
                  <div className="min-w-0">
                    <h2 className="truncate text-sm font-semibold">{base.name}</h2>
                    <p className="mt-0.5 text-xs text-[var(--db-text-muted)]">
                      {new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' }).format(
                        new Date(base.createdAt),
                      )}
                    </p>
                  </div>
                </Link>

                <div className="flex shrink-0 items-center gap-1">
                  <button
                    type="button"
                    onClick={() => openEdit(base)}
                    aria-label={`${t.rename} ${base.name}`}
                    className="inline-flex h-8 w-8 items-center justify-center rounded-md text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                  >
                    <Pencil aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    onClick={() => trashBase.mutate(base.id)}
                    aria-label={`${t.moveToTrash}: ${base.name}`}
                    className="inline-flex h-8 w-8 items-center justify-center rounded-md text-[var(--db-text-muted)] hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)] focus-visible:outline-2 focus-visible:outline-[var(--db-danger)]"
                  >
                    <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                  </button>
                </div>
              </li>
            ))}
          </ul>
        )}
      </div>

      <Modal
        open={modalMode !== 'closed'}
        onClose={() => setModalMode('closed')}
        title={modalMode === 'create' ? t.createBaseTitle : t.editBaseTitle}
        closeLabel={t.close}
      >
        <form onSubmit={handleSave} className="space-y-4">
          {formError ? (
            <div
              role="alert"
              className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
            >
              {describeError(formError)}
            </div>
          ) : null}

          <div>
            <label htmlFor={nameId} className="mb-1.5 block text-sm font-medium">
              {t.baseName}
            </label>
            <input
              id={nameId}
              type="text"
              required
              maxLength={120}
              value={name}
              onChange={(e) => setName(e.target.value)}
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
            />
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div>
              <label htmlFor={iconId} className="mb-1.5 block text-sm font-medium">
                {t.baseIcon}
              </label>
              <input
                id={iconId}
                type="text"
                maxLength={16}
                placeholder="📊"
                value={icon}
                onChange={(e) => setIcon(e.target.value)}
                className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
              />
            </div>

            <div>
              <label htmlFor={colorId} className="mb-1.5 block text-sm font-medium">
                {t.baseColor}
              </label>
              <div className="flex items-center gap-1.5 pt-1">
                {PRESET_COLORS.map((hex) => (
                  <button
                    key={hex}
                    type="button"
                    aria-label={hex}
                    aria-pressed={color === hex}
                    onClick={() => setColor(hex)}
                    style={{ backgroundColor: hex }}
                    className={`h-7 w-7 rounded-full transition ${
                      color === hex
                        ? 'ring-2 ring-[var(--db-text)] ring-offset-2 ring-offset-[var(--db-surface)]'
                        : ''
                    }`}
                  />
                ))}
                <input
                  id={colorId}
                  type="color"
                  value={color}
                  onChange={(e) => setColor(e.target.value)}
                  className="h-7 w-7 cursor-pointer rounded border-0 bg-transparent p-0"
                />
              </div>
            </div>
          </div>

          <div className="flex justify-end gap-2 pt-2">
            <button
              type="button"
              onClick={() => setModalMode('closed')}
              className="rounded-lg border border-[var(--db-border)] px-3.5 py-2 text-sm font-medium hover:bg-[var(--db-surface-hover)]"
            >
              {t.cancel}
            </button>
            <button
              type="submit"
              disabled={createBase.isPending || updateBase.isPending}
              className="rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)] disabled:opacity-60"
            >
              {modalMode === 'create' ? t.create : t.save}
            </button>
          </div>
        </form>
      </Modal>
    </AppShell>
  )
}
