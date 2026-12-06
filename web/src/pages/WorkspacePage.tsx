import { Link, useNavigate, useRouterState } from '@tanstack/react-router'
import { Bot, Database, Pencil, Plus, Search, Trash2 } from 'lucide-react'
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { AppShell } from '../components/AppShell'
import type { PaletteCommand } from '../components/CommandPalette'
import { ConnectAgentModal } from '../components/ConnectAgentModal'
import { Modal } from '../components/Modal'
import { useToast } from '../components/Toast'
import { describe as describeError } from '../lib/api/errors'
import { forgetInvitation } from '../lib/api/invitations'
import {
  type Base,
  useBases,
  useCreateBase,
  useImportBase,
  useSession,
  useTrashBase,
  useUpdateBase,
} from '../lib/api/queries'
import { fill, type Messages, useI18n } from '../lib/i18n'
import { usePermissions } from '../lib/permissions'
import { useWorkspaceRealtime } from '../lib/realtime-context'
import { takeSearchParams, useTakenSearchParams } from '../lib/ssoErrors'
import { parseTemplate, type Template, templateCounts } from '../lib/templates'

const PRESET_COLORS = ['#2457e6', '#059669', '#d97706', '#dc2626', '#7c3aed', '#0891b2']

function invitationErrorMessage(code: string, t: Messages): string {
  switch (code) {
    case 'invitation_email':
      return t.invitationErrorEmail
    case 'invitation_expired':
      return t.invitationErrorExpired
    default:
      return t.invitationErrorInvalid
  }
}

export function WorkspacePage() {
  const { t, locale } = useI18n()
  const { notify } = useToast()
  const { session } = useSession()
  const navigate = useNavigate()

  const [selectedWorkspaceId, setSelectedWorkspaceId] = useState<string | undefined>(undefined)
  const search = useRouterState({ select: (s) => s.location.searchStr })
  // A notification about a workspace links here with ?workspace=<id>.
  useEffect(() => {
    if (!search) return
    const { workspace } = takeSearchParams(['workspace'])
    if (workspace) setSelectedWorkspaceId(workspace)
  }, [search])
  const workspaceId = selectedWorkspaceId ?? session?.workspaces?.[0]?.id
  const activeWorkspace = session?.workspaces?.find((ws) => ws.id === workspaceId)

  useWorkspaceRealtime(workspaceId)
  const { can } = usePermissions(workspaceId)
  const canEdit = can('schema.edit')

  const bases = useBases(workspaceId)
  const createBase = useCreateBase(workspaceId)
  const importBase = useImportBase(workspaceId)
  const updateBase = useUpdateBase(workspaceId)
  const trashBase = useTrashBase(workspaceId)

  const [filter, setFilter] = useState('')
  const [modalMode, setModalMode] = useState<'closed' | 'create' | 'edit'>('closed')
  const [editingBase, setEditingBase] = useState<Base | null>(null)
  // M6-A09: the base an AI agent is being connected to.
  const [connectBase, setConnectBase] = useState<Base | null>(null)
  const [name, setName] = useState('')
  const [template, setTemplate] = useState('')
  // A template file the user chose to import instead of a starter.
  const [importFile, setImportFile] = useState<Template>()
  const [importIncludeRecords, setImportIncludeRecords] = useState(false)
  const [importError, setImportError] = useState<string>()
  const [icon, setIcon] = useState('')
  const [color, setColor] = useState(PRESET_COLORS[0] ?? '#2457e6')

  const nameId = useId()
  const iconId = useId()
  const colorId = useId()
  const filterId = useId()
  const templateFileId = useId()
  const importRecordsId = useId()

  useEffect(() => {
    document.title = `${t.basesTitle} | ${t.appName}`
  }, [t])

  // Back from accepting an invitation: open the workspace just joined, or
  // say why joining did not work.
  const invitation = useTakenSearchParams(['joined', 'invitationError'])
  useEffect(() => {
    if (invitation.joined) {
      // Joined through a provider sign-in: the token that waited for it is
      // spent, or the next sign-in would offer the invitation again.
      forgetInvitation()
      setSelectedWorkspaceId(invitation.joined)
    } else if (invitation.invitationError) {
      forgetInvitation()
      notify(invitationErrorMessage(invitation.invitationError, t), 'error')
    }
  }, [invitation, notify, t])
  const joinedName = session?.workspaces?.find((ws) => ws.id === invitation.joined)?.name
  const welcomed = useRef(false)
  useEffect(() => {
    if (!joinedName || welcomed.current) return
    welcomed.current = true
    notify(fill(t.invitationJoined, { workspace: joinedName }))
  }, [joinedName, notify, t])

  const openCreate = useCallback(() => {
    setEditingBase(null)
    setName('')
    setTemplate('')
    setImportFile(undefined)
    setImportIncludeRecords(false)
    setImportError(undefined)
    setIcon('')
    setColor(PRESET_COLORS[0] ?? '#2457e6')
    setModalMode('create')
  }, [])

  const openEdit = (base: Base) => {
    setEditingBase(base)
    setName(base.name)
    setIcon(base.icon)
    setColor(base.color || PRESET_COLORS[0] || '#2457e6')
    setModalMode('edit')
  }

  // readTemplateFile reads the file the user chose. A file that is not a
  // template is said so under the field; the rest of the form is left alone.
  const readTemplateFile = async (file: File | undefined) => {
    setImportError(undefined)
    if (!file) return
    const doc = parseTemplate(await file.text())
    if (!doc) {
      setImportError(t.importTemplateInvalid)
      return
    }
    setImportFile(doc)
    if (!name.trim() && doc.name) setName(doc.name)
  }

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      if (modalMode === 'create' && importFile) {
        const created = await importBase.mutateAsync({
          template: importFile,
          name: name.trim() || undefined,
          icon: icon.trim() || undefined,
          color: color || undefined,
          includeRecords: importIncludeRecords,
        })
        setModalMode('closed')
        notify(t.baseImported)
        await navigate({ to: '/bases/$baseId', params: { baseId: created.id } })
      } else if (modalMode === 'create') {
        const created = await createBase.mutateAsync({
          name: name.trim(),
          template: template || undefined,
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
        notify(t.baseUpdated)
      }
    } catch {
      // Displayed via mutation error.
    }
  }

  const filteredBases = useMemo(() => {
    const list = bases.data ?? []
    const q = filter.trim().toLowerCase()
    if (!q) return list
    return list.filter((b) => b.name.toLowerCase().includes(q))
  }, [bases.data, filter])

  const extraCommands = useMemo<PaletteCommand[]>(
    () =>
      canEdit
        ? [
            {
              id: 'action:new-base',
              label: t.newBase,
              group: t.basesTitle,
              onSelect: openCreate,
            },
          ]
        : [],
    [t, openCreate, canEdit],
  )

  const formError =
    modalMode === 'create' ? (createBase.error ?? importBase.error) : updateBase.error

  return (
    <AppShell
      workspaceId={workspaceId}
      onSelectWorkspace={setSelectedWorkspaceId}
      extraCommands={extraCommands}
    >
      <div className="mx-auto w-full max-w-5xl flex-1 overflow-y-auto px-6 py-8">
        <div className="mb-6 flex flex-wrap items-end justify-between gap-4 border-b border-[var(--db-border-subtle)] pb-5">
          <div>
            {activeWorkspace ? (
              <p className="mb-1 text-xs font-medium text-[var(--db-text-muted)]">
                {activeWorkspace.name}
              </p>
            ) : null}
            <div className="flex items-center gap-2.5">
              <h1 className="text-2xl font-semibold tracking-tight">{t.basesTitle}</h1>
              {bases.data ? (
                <span className="rounded-full bg-[var(--db-surface-muted)] px-2.5 py-0.5 text-xs font-medium tabular-nums text-[var(--db-text-muted)]">
                  {bases.data.length}
                </span>
              ) : null}
            </div>
          </div>

          <div className="flex items-center gap-2.5">
            {bases.data && bases.data.length > 0 ? (
              <div className="relative">
                <label htmlFor={filterId} className="sr-only">
                  {t.filterBasesPlaceholder}
                </label>
                <Search
                  aria-hidden="true"
                  className="pointer-events-none absolute top-1/2 left-2.5 h-3.5 w-3.5 -translate-y-1/2 text-[var(--db-text-muted)]"
                />
                <input
                  id={filterId}
                  type="search"
                  value={filter}
                  onChange={(e) => setFilter(e.target.value)}
                  placeholder={t.filterBasesPlaceholder}
                  className="h-9 w-44 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] pr-3 pl-8 text-xs text-[var(--db-text)] placeholder:text-[var(--db-text-muted)] transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] sm:w-56"
                />
              </div>
            ) : null}

            {canEdit ? (
              <button
                type="button"
                onClick={openCreate}
                className="inline-flex min-h-9 items-center gap-1.5 rounded-lg bg-[var(--db-accent)] px-3.5 py-2 text-sm font-medium text-[var(--db-accent-text)] shadow-xs transition hover:bg-[var(--db-accent-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
              >
                <Plus aria-hidden="true" className="h-4 w-4" />
                {t.newBase}
              </button>
            ) : null}
          </div>
        </div>

        {bases.isPending ? (
          <output className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3" aria-busy="true">
            <span className="sr-only">{t.loading}</span>
            {[0, 1, 2].map((idx) => (
              <div
                key={idx}
                className="flex items-center gap-3.5 rounded-xl border border-[var(--db-border-subtle)] bg-[var(--db-surface)] p-4"
              >
                <div className="h-11 w-11 shrink-0 rounded-xl bg-[var(--db-surface-muted)] motion-safe:animate-pulse" />
                <div className="flex-1 space-y-2">
                  <div className="h-3.5 w-2/3 rounded bg-[var(--db-surface-muted)] motion-safe:animate-pulse" />
                  <div className="h-3 w-1/3 rounded bg-[var(--db-surface-subtle)] motion-safe:animate-pulse" />
                </div>
              </div>
            ))}
          </output>
        ) : bases.error ? (
          <div
            role="alert"
            className="rounded-xl border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-4 py-3 text-sm text-[var(--db-danger)]"
          >
            {describeError(bases.error)}
          </div>
        ) : !bases.data || bases.data.length === 0 ? (
          <div className="flex flex-col items-center rounded-2xl border border-dashed border-[var(--db-border)] bg-[var(--db-surface)] px-6 py-14 text-center">
            <div className="mb-4 flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--db-accent-soft)] text-[var(--db-accent)]">
              <Database aria-hidden="true" className="h-6 w-6" />
            </div>
            <p className="mb-5 max-w-sm text-sm text-[var(--db-text-muted)]">{t.noBases}</p>
            {canEdit ? (
              <button
                type="button"
                onClick={openCreate}
                className="inline-flex min-h-9 items-center gap-1.5 rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)] shadow-xs transition hover:bg-[var(--db-accent-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
              >
                <Plus aria-hidden="true" className="h-4 w-4" />
                {t.newBase}
              </button>
            ) : null}
          </div>
        ) : filteredBases.length === 0 ? (
          <div className="rounded-xl border border-[var(--db-border-subtle)] bg-[var(--db-surface)] px-6 py-10 text-center text-sm text-[var(--db-text-muted)]">
            {t.noMatchingBases}
          </div>
        ) : (
          <ul className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
            {filteredBases.map((base) => (
              <li
                key={base.id}
                className="group relative flex items-center justify-between gap-3 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface)] p-4 shadow-2xs transition hover:border-[var(--db-accent)]/60 hover:shadow-sm"
              >
                <Link
                  to="/bases/$baseId"
                  params={{ baseId: base.id }}
                  className="flex min-w-0 flex-1 items-center gap-3.5 rounded-lg focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-[var(--db-accent)]"
                >
                  <span
                    aria-hidden="true"
                    className="flex h-11 w-11 shrink-0 items-center justify-center rounded-xl text-lg font-semibold text-white shadow-xs"
                    style={{ backgroundColor: base.color || '#2457e6' }}
                  >
                    {base.icon || base.name.slice(0, 2).toUpperCase()}
                  </span>
                  <div className="min-w-0">
                    <h2 className="truncate text-sm font-semibold text-[var(--db-text)] group-hover:text-[var(--db-accent)]">
                      {base.name}
                    </h2>
                    <p className="mt-0.5 text-xs text-[var(--db-text-muted)]">
                      {new Intl.DateTimeFormat(locale, { dateStyle: 'medium' }).format(
                        new Date(base.createdAt),
                      )}
                    </p>
                  </div>
                </Link>

                <button
                  type="button"
                  onClick={() => setConnectBase(base)}
                  aria-label={fill(t.connectAgentBaseTitle, { name: base.name })}
                  title={t.connectAgentEntry}
                  className="ml-auto inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
                >
                  <Bot aria-hidden="true" className="h-3.5 w-3.5" />
                </button>

                {canEdit ? (
                  <div className="flex shrink-0 items-center gap-0.5">
                    <button
                      type="button"
                      onClick={() => openEdit(base)}
                      aria-label={`${t.rename} ${base.name}`}
                      title={t.editBaseTitle}
                      className="inline-flex h-8 w-8 items-center justify-center rounded-lg text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
                    >
                      <Pencil aria-hidden="true" className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      onClick={() =>
                        trashBase.mutate(base.id, {
                          onSuccess: () => notify(t.baseTrashed, 'info'),
                        })
                      }
                      aria-label={`${t.moveToTrash}: ${base.name}`}
                      title={t.moveToTrash}
                      className="inline-flex h-8 w-8 items-center justify-center rounded-lg text-[var(--db-text-muted)] transition-colors hover:bg-[var(--db-danger-soft)] hover:text-[var(--db-danger)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-danger)]"
                    >
                      <Trash2 aria-hidden="true" className="h-3.5 w-3.5" />
                    </button>
                  </div>
                ) : null}
              </li>
            ))}
          </ul>
        )}
      </div>

      {connectBase ? (
        <ConnectAgentModal
          open
          onClose={() => setConnectBase(null)}
          workspaceId={workspaceId}
          baseId={connectBase.id}
        />
      ) : null}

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
              className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
            />
          </div>

          {modalMode === 'create' && !importFile ? (
            <div>
              <label htmlFor="base-template" className="mb-1.5 block text-sm font-medium">
                {t.baseTemplate}
              </label>
              <select
                id="base-template"
                value={template}
                onChange={(e) => setTemplate(e.target.value)}
                className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm"
              >
                <option value="">{t.blankBase}</option>
                <option value="project-tracker">{t.projectTracker}</option>
                <option value="crm">CRM</option>
                <option value="inventory">{t.inventoryTemplate}</option>
                <option value="content-calendar">{t.contentCalendar}</option>
              </select>
            </div>
          ) : null}

          {modalMode === 'create' ? (
            <div>
              <label htmlFor={templateFileId} className="mb-1.5 block text-sm font-medium">
                {t.importTemplateFile}
              </label>
              <p
                id={`${templateFileId}-hint`}
                className="mb-1.5 text-xs text-[var(--db-text-muted)]"
              >
                {t.importTemplateHint}
              </p>
              {importFile ? (
                <div className="flex items-center justify-between gap-3 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface-muted)] px-3 py-2 text-sm">
                  <div>
                    <p className="font-medium">{importFile.name || t.importTemplateFile}</p>
                    <p className="text-xs text-[var(--db-text-muted)]">
                      {fill(t.importTemplateSummary, {
                        tables: templateCounts(importFile).tables,
                        views: templateCounts(importFile).views,
                      })}
                    </p>
                  </div>
                  <button
                    type="button"
                    onClick={() => {
                      setImportFile(undefined)
                      setImportIncludeRecords(false)
                    }}
                    className="text-xs font-medium text-[var(--db-accent)] hover:underline focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                  >
                    {t.importRemoveFile}
                  </button>
                </div>
              ) : (
                <input
                  id={templateFileId}
                  type="file"
                  accept=".json,application/json"
                  aria-describedby={`${templateFileId}-hint`}
                  onChange={(e) => void readTemplateFile(e.target.files?.[0])}
                  className="block w-full text-sm text-[var(--db-text-muted)] file:mr-3 file:rounded-md file:border-0 file:bg-[var(--db-surface-muted)] file:px-3 file:py-1.5 file:text-sm file:font-medium file:text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-[var(--db-accent)]"
                />
              )}
              {importError ? (
                <p role="alert" className="mt-1.5 text-sm text-[var(--db-danger)]">
                  {importError}
                </p>
              ) : null}
              {importFile ? (
                <p className="mt-2 text-xs text-[var(--db-text-muted)]">
                  {templateCounts(importFile).records ? (
                    <label className="inline-flex cursor-pointer items-center gap-2 text-sm text-[var(--db-text)]">
                      <input
                        id={importRecordsId}
                        type="checkbox"
                        checked={importIncludeRecords}
                        onChange={(e) => setImportIncludeRecords(e.target.checked)}
                        className="accent-[var(--db-accent)]"
                      />
                      {t.importIncludeRecords}
                    </label>
                  ) : (
                    t.importNoRecords
                  )}
                </p>
              ) : null}
            </div>
          ) : null}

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
                className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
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
                    className={`h-7 w-7 rounded-full transition focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)] ${
                      color === hex
                        ? 'ring-2 ring-[var(--db-text)] ring-offset-2 ring-offset-[var(--db-surface-elevated)]'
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
              className="rounded-lg border border-[var(--db-border)] px-3.5 py-2 text-sm font-medium transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              {t.cancel}
            </button>
            <button
              type="submit"
              disabled={createBase.isPending || importBase.isPending || updateBase.isPending}
              className="rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)] transition hover:bg-[var(--db-accent-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
            >
              {modalMode === 'create' ? t.create : t.save}
            </button>
          </div>
        </form>
      </Modal>
    </AppShell>
  )
}
