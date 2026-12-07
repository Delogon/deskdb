import { type SelectOptionDraft, SelectOptionManager } from '../SelectOptionManager'
import {
  type DefaultDraft,
  headingClassName,
  type OptionEditor,
  type Options,
  sectionClassName,
} from './types'

/** The options of a single or multiple choice, and the options the server held when the dialog opened. */
export interface SelectDraft {
  options: SelectOptionDraft[]
  expected?: Options
}

let optionKeys = 0
const nextKey = () => `opt-${++optionKeys}`

function parse(options: Options | undefined): SelectDraft {
  const raw = options?.options
  const drafts: SelectOptionDraft[] = []
  for (const item of Array.isArray(raw) ? raw : []) {
    if (typeof item !== 'object' || item === null) continue
    const rec = item as Record<string, unknown>
    if (typeof rec.name !== 'string') continue
    const id = typeof rec.id === 'string' && rec.id ? rec.id : undefined
    drafts.push({
      key: id ?? nextKey(),
      ...(id ? { id } : {}),
      name: rec.name,
      color:
        typeof rec.color === 'string' && /^#[0-9a-fA-F]{6}$/.test(rec.color)
          ? rec.color.toLowerCase()
          : '',
    })
  }
  return { options: drafts, expected: options }
}

/** The options that already exist on the server, which a default value can name. */
export const savedOptions = (draft: SelectDraft) =>
  draft.options.filter((opt): opt is SelectOptionDraft & { id: string } => Boolean(opt.id))

/** After a merge: the sources are gone, a default on one moves to the target, and the saved options are the server's. */
export function mergedSelect(
  draft: SelectDraft,
  value: DefaultDraft,
  sourceIds: string[],
  targetId: string,
  saved: Options,
): { draft: SelectDraft; value: DefaultDraft } {
  const sources = new Set(sourceIds)
  return {
    draft: {
      options: draft.options.filter((opt) => !opt.id || !sources.has(opt.id)),
      expected: saved,
    },
    value: {
      input: sources.has(value.input) ? targetId : value.input,
      multi: [...new Set(value.multi.map((id) => (sources.has(id) ? targetId : id)))],
    },
  }
}

export const selectOptions: OptionEditor<SelectDraft> = {
  parse,
  build: ({ options }) => ({
    options: options.map((opt) => ({
      ...(opt.id ? { id: opt.id } : {}),
      name: opt.name.trim(),
      color: opt.color,
    })),
  }),
  validate: ({ options }, t) => {
    const seen = new Set<string>()
    for (const opt of options) {
      const name = opt.name.trim()
      if (!name) return t.fieldModalEmptyOption
      const key = name.toLowerCase()
      if (seen.has(key)) return t.fieldModalDuplicateOption
      seen.add(key)
    }
    return undefined
  },
  expected: (draft) => draft.expected,
  // A default that names an option that is gone is dropped.
  fitDefault: ({ options }, value) => {
    const ids = new Set(options.map((opt) => opt.id))
    return {
      input: value.input && !ids.has(value.input) ? '' : value.input,
      multi: value.multi.filter((id) => ids.has(id)),
    }
  },
  Editor: ({ draft, onChange, env, t }) => (
    <section className={sectionClassName}>
      <h2 className={headingClassName}>{t.fieldModalOptions}</h2>
      <SelectOptionManager
        options={draft.options}
        onChange={(options) => onChange({ ...draft, options })}
        onMerge={env.onMerge}
        merging={env.merging}
        saving={env.pending}
      />
    </section>
  ),
}
