// The form contract on the client: what a form shows and when. It mirrors the
// server's contract in internal/views/formcontract.go and the rules in
// docs/FORMS.md, so the signed-in preview hides exactly what the server would
// hide for the same values.

export type FormConditionOperator = 'is' | 'isNot' | 'isEmpty' | 'isNotEmpty'

export interface FormCondition {
  /** The field whose value decides. */
  fieldId: string
  operator: FormConditionOperator
  /** What is and isNot compare against, as text. */
  value?: string
}

export type FormCoverHeight = 'small' | 'medium' | 'large'

export interface FormCover {
  imageUrl?: string
  height?: FormCoverHeight
}

export type FormTheme = 'auto' | 'light' | 'dark'

export interface FormFieldSetting {
  fieldId: string
  label?: string
  help?: string
  required?: boolean
  /** Keeps the field out of the form without forgetting its settings. */
  hidden?: boolean
  /** All conditions must match for the field to be shown. */
  conditions?: FormCondition[]
}

export interface FormSettings {
  cover?: FormCover
  theme?: FormTheme
  accent?: string
  fields: FormFieldSetting[]
}

export const formConditionOperators: readonly FormConditionOperator[] = [
  'is',
  'isNot',
  'isEmpty',
  'isNotEmpty',
]

export const formThemes: readonly FormTheme[] = ['auto', 'light', 'dark']

export const formCoverHeights: readonly FormCoverHeight[] = ['small', 'medium', 'large']

/** The most conditions one field may carry, as the server allows. */
export const maxFormConditions = 5

/** The most characters a comparison value may have, as the server allows. */
export const maxConditionValue = 200

/** accented colours are written as #rrggbb, as the server requires. */
export const accentPattern = /^#[0-9a-f]{6}$/

/** accentText picks the readable text colour for an accent background. */
export function accentText(accent: string): string {
  if (!accentPattern.test(accent)) return '#ffffff'
  const channel = (start: number) => {
    const value = Number.parseInt(accent.slice(start, start + 2), 16) / 255
    return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4
  }
  const luminance = 0.2126 * channel(1) + 0.7152 * channel(3) + 0.0722 * channel(5)
  return luminance > 0.45 ? '#0a1222' : '#ffffff'
}

/** FormFieldLike is what a form needs to know about a field of the table. */
export interface FormFieldLike {
  id: string
  name: string
  type: string
  description?: string
  readOnly?: boolean
  required?: boolean
  defaultValue?: unknown
  /** The field's options, which hold the choices of a single select. */
  options?: unknown
}

export function acceptsFormInput(field: { readOnly?: boolean; type: string }): boolean {
  return field.type === 'attachment' || (!field.readOnly && field.type !== 'link')
}

/**
 * conditionField reports whether a field can decide another field's
 * visibility. Lists, files and dates are left out: the server refuses them
 * because their values compare ambiguously.
 */
export function conditionField(field: { type: string }): boolean {
  switch (field.type) {
    case 'text':
    case 'longText':
    case 'email':
    case 'url':
    case 'phone':
    case 'number':
    case 'rating':
    case 'checkbox':
    case 'singleSelect':
    case 'collaborator':
      return true
    default:
      return false
  }
}

/** conditionText is the comparable text of a value, as the server reads it. */
export function conditionText(value: unknown): string {
  if (value == null) return ''
  if (typeof value === 'string') return value.trim()
  if (typeof value === 'boolean') return value ? 'true' : 'false'
  if (typeof value === 'number') return Number.isFinite(value) ? String(value) : ''
  return ''
}

/** conditionMatches reports whether one condition holds for a value. */
export function conditionMatches(
  field: { type: string },
  condition: FormCondition,
  value: unknown,
): boolean {
  const actual = conditionText(value)
  const expected = (condition.value ?? '').trim()
  switch (condition.operator) {
    case 'isEmpty':
      return actual === ''
    case 'isNotEmpty':
      return actual !== ''
    case 'is':
      return valuesMatch(field, actual, expected)
    case 'isNot':
      return !valuesMatch(field, actual, expected)
    default:
      return false
  }
}

function valuesMatch(field: { type: string }, actual: string, expected: string): boolean {
  if (field.type === 'number' || field.type === 'rating') {
    if (actual === '' || expected === '') return false
    const left = Number(actual)
    const right = Number(expected)
    return Number.isFinite(left) && Number.isFinite(right) && left === right
  }
  return actual === expected
}

/** selectOptionIDs reads the option ids of a single select field. */
function selectOptionIDs(options: unknown): string[] {
  const raw =
    options && typeof options === 'object' && 'options' in options ? options.options : null
  if (!Array.isArray(raw)) return []
  const ids: string[] = []
  for (const item of raw) {
    if (item && typeof item === 'object' && typeof (item as { id?: unknown }).id === 'string') {
      ids.push((item as { id: string }).id)
    }
  }
  return ids
}

/**
 * conditionValueFits reports whether a comparison value suits the field that
 * decides, as the server requires when a form is saved.
 */
export function conditionValueFits(
  field: { type: string; options?: unknown },
  value: string,
): boolean {
  switch (field.type) {
    case 'checkbox':
      return value === 'true' || value === 'false'
    case 'number':
    case 'rating':
      return value.trim() !== '' && Number.isFinite(Number(value))
    case 'singleSelect':
      return selectOptionIDs(field.options).includes(value)
    default:
      return true
  }
}

/** A field of the form together with the field it renders. */
export interface FormFieldPlan<F extends FormFieldLike = FormFieldLike> {
  field: F
  setting: FormFieldSetting
}

/** A form field the table requires and that has no default. */
export function requiredWithoutDefault(field: {
  required?: boolean
  defaultValue?: unknown
}): boolean {
  return Boolean(field.required) && field.defaultValue == null
}

/**
 * formPlan resolves the saved settings against the table the way the server
 * builds its contract: the fields in the order the editor saved them, hidden
 * ones included, followed by the required fields the form must show. Fields
 * the table no longer has, and conditions the table can no longer decide,
 * are left out, so the preview hides exactly what the server would hide.
 */
export function formPlan<F extends FormFieldLike>(
  fields: readonly F[],
  settings?: FormSettings,
): FormFieldPlan<F>[] {
  const inputs = fields.filter(acceptsFormInput)
  const plan: FormFieldPlan<F>[] = []
  if (!settings) {
    for (const field of inputs) plan.push({ field, setting: { fieldId: field.id } })
  } else {
    const listed = new Set<string>()
    for (const setting of settings.fields ?? []) {
      const field = inputs.find((item) => item.id === setting.fieldId)
      if (!field || listed.has(field.id)) continue
      listed.add(field.id)
      plan.push({ field, setting: { ...setting } })
    }
    for (const field of inputs) {
      if (listed.has(field.id) || !requiredWithoutDefault(field)) continue
      listed.add(field.id)
      plan.push({ field, setting: { fieldId: field.id, required: true } })
    }
  }
  forceRequiredShown(plan)
  resolveFormConditions(plan)
  breakConditionLoops(plan)
  return plan
}

/**
 * forceRequiredShown keeps a field the table requires without a default
 * shown and unconditional. The record could not be created otherwise, so
 * the server refuses such a form; this guards one edited by hand, or saved
 * before the table changed.
 */
function forceRequiredShown(plan: FormFieldPlan[]): void {
  for (const entry of plan) {
    if (!requiredWithoutDefault(entry.field)) continue
    entry.setting.hidden = false
    entry.setting.conditions = []
  }
}

/**
 * resolveFormConditions keeps only the conditions the server keeps: the
 * deciding field must be on the form, shown, of a type that compares, and
 * the comparison must be valid for it. Saving refuses the rest, so this
 * guards a form whose table changed after it was saved.
 */
function resolveFormConditions(plan: FormFieldPlan[]): void {
  const position = new Map(plan.map((entry, index) => [entry.field.id, index]))
  for (let index = 0; index < plan.length; index++) {
    const entry = plan[index]
    if (!entry) continue
    const conditions = entry.setting.conditions ?? []
    if (!conditions.length) continue
    const kept: FormCondition[] = []
    const seen = new Set<string>()
    for (const condition of conditions) {
      if (kept.length >= maxFormConditions) break
      const controller = position.get(condition.fieldId)
      if (controller === undefined || controller === index) continue
      const target = plan[controller]
      if (!target || !conditionField(target.field) || target.setting.hidden) continue
      let value = (condition.value ?? '').trim()
      switch (condition.operator) {
        case 'is':
        case 'isNot':
          if (value === '' || value.length > maxConditionValue) continue
          if (!conditionValueFits(target.field, value)) continue
          break
        case 'isEmpty':
        case 'isNotEmpty':
          value = ''
          break
        default:
          continue
      }
      const key = `${condition.fieldId}\u0000${condition.operator}\u0000${value}`
      if (seen.has(key)) continue
      seen.add(key)
      kept.push(
        value
          ? { fieldId: condition.fieldId, operator: condition.operator, value }
          : { fieldId: condition.fieldId, operator: condition.operator },
      )
    }
    entry.setting.conditions = kept
  }
}

/**
 * breakConditionLoops clears the conditions of a field whose visibility would
 * depend on itself, as the server does when it builds the contract. Saving
 * refuses such a form, so this only guards a configuration edited by hand.
 */
function breakConditionLoops(plan: FormFieldPlan[]): void {
  const index = new Map(plan.map((entry, position) => [entry.field.id, position]))
  for (let pass = 0; pass <= plan.length; pass++) {
    let changed = false
    for (let position = 0; position < plan.length; position++) {
      const entry = plan[position]
      if (!entry?.setting.conditions?.length) continue
      if (!loopsBack(plan, index, position, new Set())) continue
      entry.setting.conditions = []
      changed = true
    }
    if (!changed) return
  }
}

function loopsBack(
  plan: readonly FormFieldPlan[],
  index: Map<string, number>,
  position: number,
  path: Set<number>,
): boolean {
  if (path.has(position)) return true
  const entry = plan[position]
  if (!entry) return false
  path.add(position)
  try {
    for (const condition of entry.setting.conditions ?? []) {
      const next = index.get(condition.fieldId)
      if (next === undefined) continue
      if (next === position || loopsBack(plan, index, next, path)) return true
    }
    return false
  } finally {
    path.delete(position)
  }
}

/**
 * visibleFormPlan keeps the fields the form shows for a set of values. A field
 * is shown when it is not hidden, every condition matches, and the fields that
 * decide are shown themselves: a value the respondent cannot see must not
 * reveal another field. Cycles are broken by showing the field, which only a
 * hand-edited configuration can reach.
 */
export function visibleFormPlan<F extends FormFieldLike>(
  plan: readonly FormFieldPlan<F>[],
  values: Record<string, unknown>,
): FormFieldPlan<F>[] {
  const byID = new Map(plan.map((entry) => [entry.field.id, entry]))
  const decided = new Map<string, boolean>()
  const deciding = new Set<string>()
  const visible = (id: string): boolean => {
    const known = decided.get(id)
    if (known !== undefined) return known
    if (deciding.has(id)) return true
    const entry = byID.get(id)
    if (!entry) return false
    if (entry.setting.hidden) {
      decided.set(id, false)
      return false
    }
    deciding.add(id)
    let shown = true
    for (const condition of entry.setting.conditions ?? []) {
      const decider = byID.get(condition.fieldId)
      if (!decider || !conditionField(decider.field)) continue
      if (
        !visible(decider.field.id) ||
        !conditionMatches(decider.field, condition, values[condition.fieldId])
      ) {
        shown = false
        break
      }
    }
    deciding.delete(id)
    decided.set(id, shown)
    return shown
  }
  return plan.filter((entry) => visible(entry.field.id))
}

/**
 * pruneFormSettings drops what the table can no longer render, so a saved form
 * survives a deleted field or a changed type. formPlan resolves the settings
 * the way the server does; this keeps the next save from writing stale parts
 * back.
 */
export function pruneFormSettings(
  settings: FormSettings,
  fields: readonly FormFieldLike[],
): FormSettings {
  const pruned = formPlan(fields, settings).map((entry) => {
    const setting = entry.setting
    if (requiredWithoutDefault(entry.field)) {
      // The server always demands and shows such a field.
      setting.hidden = false
      setting.conditions = []
      setting.required = true
    }
    return setting
  })
  const cover = settings.cover?.imageUrl?.trim()
    ? {
        ...settings.cover,
        imageUrl: settings.cover.imageUrl.trim(),
      }
    : undefined
  const theme = settings.theme && formThemes.includes(settings.theme) ? settings.theme : undefined
  const accent =
    settings.accent && accentPattern.test(settings.accent) ? settings.accent : undefined
  return {
    ...(cover ? { cover } : {}),
    ...(theme ? { theme } : {}),
    ...(accent ? { accent } : {}),
    fields: pruned,
  }
}
