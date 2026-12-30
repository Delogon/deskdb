// The settings of the page itself: its name, icon, variables and access.
import { ChevronRight, Plus } from 'lucide-react'
import { useState } from 'react'
import { Button, TextInput } from '../../../components/ui'
import type { Page, PageProblem, PageVariable } from '../../../lib/api/pages'
import { fill } from '../../../lib/i18n'
import { usePageText } from '../../../locales/pages'
import { useEditorKit } from './context'
import type { Draft } from './history'
import { PageAccessSelect } from './PageAccessSelect'
import { NewVariable, useVariableTypes, VariableKind } from './pickers'
import { Group, Problems, Row } from './Row'
import { problemsAt } from './schema'
import { VariableValue } from './values'
import { isBuiltin, namePattern } from './variables'

const allTypes: readonly PageVariable['type'][] = [
  'select',
  'person',
  'dateRange',
  'text',
  'checkbox',
  'record',
  'number',
  'date',
]

/** The name of a variable. It takes effect when it is left, because blocks follow it. */
function NameInput({
  variable,
  taken,
  onRename,
  ...wiring
}: {
  variable: PageVariable
  taken: (name: string) => boolean
  onRename: (name: string) => void
}) {
  const [draft, setDraft] = useState(variable.name)
  const good = draft === variable.name || (namePattern.test(draft) && !taken(draft))
  const commit = () => {
    if (!good) setDraft(variable.name)
    else if (draft !== variable.name) onRename(draft)
  }
  return (
    <TextInput
      {...wiring}
      value={draft}
      maxLength={32}
      aria-invalid={good ? undefined : true}
      onChange={(event) => setDraft(event.target.value)}
      onBlur={commit}
      onKeyDown={(event) => event.key === 'Enter' && commit()}
    />
  )
}

export function PageSettings({
  page,
  draft,
  problems,
  revision,
  usedBy,
  onName,
  onIcon,
  onVariables,
  onRename,
  onAccess,
}: {
  page: Page
  draft: Draft
  problems: readonly PageProblem[]
  revision: number
  /** The names of the blocks that use a variable. */
  usedBy: (variable: string) => string[]
  onName: (name: string) => void
  onIcon: (icon: string) => void
  onVariables: (variables: PageVariable[], key?: string) => void
  onRename: (from: string, to: string) => void
  onAccess: (page: Page) => void
}) {
  const text = usePageText()
  const types = useVariableTypes()
  const { variables } = useEditorKit()
  const [adding, setAdding] = useState(false)
  const change = (index: number, next: PageVariable) =>
    onVariables(
      variables.map((variable, place) => (place === index ? next : variable)),
      `variable:${index}`,
    )
  return (
    <div className="space-y-5">
      <div className="grid grid-cols-[1fr_5rem] gap-3">
        <Row label={text.editorPageName}>
          <TextInput
            value={draft.name}
            maxLength={120}
            aria-invalid={draft.name.trim() === '' || undefined}
            onChange={(event) => onName(event.target.value)}
          />
        </Row>
        <Row label={text.editorPageIcon}>
          <TextInput
            value={draft.icon}
            maxLength={32}
            onChange={(event) => onIcon(event.target.value)}
          />
        </Row>
      </div>
      <PageAccessSelect page={page} onSaved={onAccess} />
      <Group
        label={text.editorVariables}
        help={text.editorVariablesHelp}
        problems={problemsAt(problems, 'variables', false)}
      >
        {variables.map((variable, index) => {
          const at = `variables[${index}]`
          const bad = problemsAt(problems, at, true)
          const users = usedBy(variable.name)
          return (
            <details
              key={`${variable.name}:${revision}`}
              open={bad.length > 0 || undefined}
              className="group rounded-md border border-[var(--db-border)]"
            >
              <summary className="flex min-h-8 cursor-pointer list-none items-center gap-1 px-2 text-sm">
                <ChevronRight
                  size={14}
                  aria-hidden="true"
                  className="shrink-0 transition-transform group-open:rotate-90"
                />
                <span className="min-w-0 truncate font-medium">{variable.name}</span>
                <span className="truncate text-xs text-[var(--db-text-muted)]">
                  {types[variable.type]}
                </span>
              </summary>
              <div className="space-y-4 px-2 pt-1 pb-3">
                <Problems list={bad} />
                <Row label={text.editorVariableName} help={text.editorVariableNameHelp}>
                  <NameInput
                    variable={variable}
                    taken={(name) =>
                      isBuiltin(name) || variables.some((other) => other.name === name)
                    }
                    onRename={(name) => onRename(variable.name, name)}
                  />
                </Row>
                <VariableKind
                  value={variable}
                  types={allTypes}
                  onChange={(next) => change(index, next)}
                />
                <Group label={text.editorDefault} help={text.editorDefaultHelp}>
                  <VariableValue
                    variable={variable}
                    label={`${text.editorDefault}: ${variable.name}`}
                    value={variable.default}
                    onChange={(value) => {
                      const { default: _, ...rest } = variable
                      change(index, value === undefined ? rest : { ...rest, default: value })
                    }}
                  />
                </Group>
                <p className="text-xs text-[var(--db-text-muted)]">
                  {users.length > 0
                    ? fill(text.editorUsedBy, { blocks: users.join(', ') })
                    : text.editorUnused}
                </p>
                <Button
                  variant="quiet"
                  onClick={() => onVariables(variables.filter((_, place) => place !== index))}
                >
                  {fill(text.editorItemRemove, { name: variable.name })}
                </Button>
              </div>
            </details>
          )
        })}
        {adding ? (
          <NewVariable
            types={allTypes}
            onCancel={() => setAdding(false)}
            onCreate={(variable) => {
              onVariables([...variables, variable])
              setAdding(false)
            }}
          />
        ) : (
          <Button variant="quiet" onClick={() => setAdding(true)}>
            <Plus size={14} aria-hidden="true" />
            {text.editorAddVariable}
          </Button>
        )}
      </Group>
    </div>
  )
}
