import type { ReactNode } from 'react'
import type { Messages } from '../../lib/i18n'
import { type CalculationDraft, calculationOptions } from './calculationOptions'
import { type FormulaDraft, formulaOptions } from './formulaOptions'
import { type LinkDraft, linkOptions } from './linkOptions'
import { type LongTextDraft, longTextOptions } from './longTextOptions'
import { type NumberDraft, numberOptions } from './numberOptions'
import { type RatingDraft, ratingOptions } from './ratingOptions'
import { type SelectDraft, selectOptions } from './selectOptions'
import type { DefaultDraft, DraftContext, EditorEnv, OptionEditor, Options } from './types'

/** The draft each editor keeps. */
export interface Drafts {
  number: NumberDraft
  rating: RatingDraft
  longText: LongTextDraft
  formula: FormulaDraft
  calculation: CalculationDraft
  link: LinkDraft
  select: SelectDraft
}

/** The editors of the field types that have options. */
const editors: { [K in keyof Drafts]: OptionEditor<Drafts[K]> } = {
  number: numberOptions,
  rating: ratingOptions,
  longText: longTextOptions,
  formula: formulaOptions,
  calculation: calculationOptions,
  link: linkOptions,
  select: selectOptions,
}

type DraftKey = keyof Drafts

/** Which editor a type of field uses. A type that is not here has no options. */
const draftKeyOf: Readonly<Record<string, DraftKey>> = {
  number: 'number',
  rating: 'rating',
  longText: 'longText',
  formula: 'formula',
  lookup: 'calculation',
  rollup: 'calculation',
  link: 'link',
  singleSelect: 'select',
  multiSelect: 'select',
}

/** Every editor's draft, read from the options the field has (or from none, for a new field). */
export function parseDrafts(options: Options | undefined, ctx: DraftContext): Drafts {
  return {
    number: numberOptions.parse(options, ctx),
    rating: ratingOptions.parse(options, ctx),
    longText: longTextOptions.parse(options, ctx),
    formula: formulaOptions.parse(options, ctx),
    calculation: calculationOptions.parse(options, ctx),
    link: linkOptions.parse(options, ctx),
    select: selectOptions.parse(options, ctx),
  }
}

/** The editor of one type of field, with the drafts it works on. */
export interface BoundEditor {
  build: (ctx: DraftContext) => Options | undefined
  validate: (t: Messages) => string | undefined
  /** Only editors of options the server checks against what it holds have this. */
  expected: (() => Options | undefined) | undefined
  /** The drafts after the person chose this type. */
  choose: (env: EditorEnv) => Drafts
  /** The default value as far as the draft lets it stand. */
  fitDefault: (value: DefaultDraft) => DefaultDraft
  render: (env: EditorEnv, t: Messages) => ReactNode
}

function bind<K extends DraftKey>(
  key: K,
  drafts: Drafts,
  setDrafts: (update: (drafts: Drafts) => Drafts) => void,
): BoundEditor {
  const editor = editors[key]
  const draft = drafts[key]
  const change = (next: Drafts[K]) => setDrafts((current) => ({ ...current, [key]: next }))
  return {
    build: (ctx) => editor.build(draft, ctx),
    validate: (t) => editor.validate?.(draft, t),
    expected: editor.expected ? () => editor.expected?.(draft) : undefined,
    choose: (env) => ({ ...drafts, [key]: editor.onChoose?.(draft, env) ?? draft }),
    fitDefault: (value) => editor.fitDefault?.(draft, value) ?? value,
    render: (env, t) => <editor.Editor draft={draft} onChange={change} env={env} t={t} />,
  }
}

/** The editor for a type of field, or none when the type has no options. */
export function editorFor(
  type: string,
  drafts: Drafts,
  setDrafts: (update: (drafts: Drafts) => Drafts) => void,
): BoundEditor | undefined {
  const key = draftKeyOf[type]
  return key ? bind(key, drafts, setDrafts) : undefined
}
