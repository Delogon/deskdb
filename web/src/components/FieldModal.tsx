import { FieldTypeIcon } from '@deskdb/grid'
import { Search } from 'lucide-react'
import { type FormEvent, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { describe as describeError } from '../lib/api/errors'
import { numberFromText, numberToText } from '../lib/api/exact'
import type { Impact } from '../lib/api/generated'
import { type Locale, type Messages, useI18n } from '../lib/i18n'
import { DependencyImpact } from './DependencyImpact'
import { FieldConversion, type FieldConversionActions } from './FieldConversion'
import { Modal } from './Modal'
import { type SelectOptionDraft, SelectOptionManager } from './SelectOptionManager'

export interface FieldModalSubmit {
  name: string
  type: string
  description: string
  options?: Record<string, unknown>
  expectedOptions?: Record<string, unknown>
  required: boolean
  unique: boolean
  defaultValue?: unknown
  clearDefault?: boolean
}

export interface FieldModalProps {
  open: boolean
  mode: 'create' | 'edit'
  initialField?: {
    id: string
    name: string
    type: string
    description?: string
    options?: Record<string, unknown>
    required?: boolean
    unique?: boolean
    defaultValue?: unknown
    readOnly?: boolean
    conversionTargets?: readonly string[] | null
  }
  users?: readonly { id: string; name: string }[]
  fields?: readonly { id: string; name: string }[]
  linkFields?: readonly { id: string; name: string; targetTableId: string }[]
  loadTargetFields?: (tableId: string) => Promise<readonly { id: string; name: string }[]>
  /** The tables of the base, which a link field can point at. */
  tables?: readonly { id: string; name: string }[]
  /** The table the field belongs to, which a link may point at too. */
  tableId?: string
  pending?: boolean
  error?: string | null
  onMerge?: (
    sourceIds: string[],
    targetId: string,
    expectedOptions: Record<string, unknown> | undefined,
  ) => Promise<Record<string, unknown>>
  merging?: boolean
  conversion?: FieldConversionActions
  dependencyPreview?: { data?: Impact; isFetching: boolean; error: Error | null }
  onClose: () => void
  onSubmit: (payload: FieldModalSubmit) => Promise<void> | void
}

type FieldTypeId =
  | 'text'
  | 'longText'
  | 'email'
  | 'url'
  | 'phone'
  | 'number'
  | 'rating'
  | 'autoNumber'
  | 'formula'
  | 'singleSelect'
  | 'multiSelect'
  | 'checkbox'
  | 'date'
  | 'dateTime'
  | 'createdTime'
  | 'lastModifiedTime'
  | 'collaborator'
  | 'attachment'
  | 'createdBy'
  | 'lastModifiedBy'
  | 'lookup'
  | 'rollup'
  | 'link'

type CategoryKey = 'text' | 'numbers' | 'selection' | 'dates' | 'people' | 'files' | 'links'
type NumberFormat = 'integer' | 'decimal' | 'percent' | 'currency'
type RatingIcon = 'star' | 'heart' | 'thumbsUp' | 'flag' | 'flame'
type LinkRelation = 'oneToMany' | 'manyToMany'
type LinkDeleteBehavior = 'clearReference' | 'blockDelete'

/** The options of a link field, as the server takes and reports them. */
interface LinkOptions {
  targetTableId: string
  relation: LinkRelation
  deleteBehavior: LinkDeleteBehavior
}

interface FieldTypeMeta {
  type: FieldTypeId
  category: CategoryKey
  keywords: string
}

const READ_ONLY_TYPES = new Set<string>([
  'autoNumber',
  'formula',
  'createdTime',
  'lastModifiedTime',
  'createdBy',
  'lastModifiedBy',
  'attachment',
  'lookup',
  'rollup',
])

const FIELD_CATEGORIES: readonly { key: CategoryKey; en: string; de: string }[] = [
  { key: 'text', en: 'Text', de: 'Text' },
  { key: 'numbers', en: 'Numbers', de: 'Zahlen' },
  { key: 'selection', en: 'Selection', de: 'Auswahl' },
  { key: 'dates', en: 'Dates', de: 'Datum & Zeit' },
  { key: 'people', en: 'People', de: 'Personen' },
  { key: 'files', en: 'Files', de: 'Dateien' },
  { key: 'links', en: 'Links', de: 'Verknüpfungen' },
]

const FIELD_TYPE_CATALOG: readonly FieldTypeMeta[] = [
  { type: 'text', category: 'text', keywords: 'string short line single text' },
  { type: 'longText', category: 'text', keywords: 'paragraph memo notes rich text markdown' },
  { type: 'email', category: 'text', keywords: 'mail address contact' },
  { type: 'url', category: 'text', keywords: 'link website http uri' },
  { type: 'phone', category: 'text', keywords: 'telephone mobile call tel' },
  { type: 'number', category: 'numbers', keywords: 'integer decimal percent currency money float' },
  { type: 'rating', category: 'numbers', keywords: 'stars score review' },
  { type: 'autoNumber', category: 'numbers', keywords: 'sequence id counter increment' },
  { type: 'formula', category: 'numbers', keywords: 'calculated expression computation' },
  { type: 'singleSelect', category: 'selection', keywords: 'dropdown enum status choice option' },
  { type: 'multiSelect', category: 'selection', keywords: 'tags labels chips multiple choices' },
  { type: 'checkbox', category: 'selection', keywords: 'boolean toggle check tick' },
  { type: 'date', category: 'dates', keywords: 'calendar day' },
  { type: 'dateTime', category: 'dates', keywords: 'timestamp clock calendar time' },
  { type: 'createdTime', category: 'dates', keywords: 'audit created timestamp' },
  { type: 'lastModifiedTime', category: 'dates', keywords: 'audit updated modified timestamp' },
  { type: 'collaborator', category: 'people', keywords: 'user member owner assignee person' },
  { type: 'attachment', category: 'files', keywords: 'file upload picture photo pdf' },
  { type: 'createdBy', category: 'people', keywords: 'author creator audit user' },
  { type: 'lastModifiedBy', category: 'people', keywords: 'editor updater audit user' },
  { type: 'lookup', category: 'selection', keywords: 'linked field derived first last count join' },
  { type: 'rollup', category: 'selection', keywords: 'linked aggregate sum average count' },
  {
    type: 'link',
    category: 'links',
    keywords: 'record relation reference connection related many to many self',
  },
]

const CURRENCY_PRESETS = ['EUR', 'USD', 'GBP', 'CHF'] as const
const NO_FIELDS: readonly { id: string; name: string }[] = []

function fieldTypeLabel(type: string, t: Messages): string {
  switch (type) {
    case 'lookup':
      return 'Lookup'
    case 'rollup':
      return 'Rollup'
    case 'text':
      return t.fieldTypeText
    case 'longText':
      return t.fieldTypeLongText
    case 'number':
      return t.fieldTypeNumber
    case 'rating':
      return t.fieldTypeRating
    case 'checkbox':
      return t.fieldTypeCheckbox
    case 'singleSelect':
      return t.fieldTypeSingleSelect
    case 'multiSelect':
      return t.fieldTypeMultiSelect
    case 'date':
      return t.fieldTypeDate
    case 'dateTime':
      return t.fieldTypeDateTime
    case 'email':
      return t.fieldTypeEmail
    case 'url':
      return t.fieldTypeUrl
    case 'phone':
      return t.fieldTypePhone
    case 'collaborator':
      return t.fieldTypeCollaborator
    case 'attachment':
      return t.fieldTypeAttachment
    case 'autoNumber':
      return t.fieldTypeAutoNumber
    case 'formula':
      return 'Formula'
    case 'createdTime':
      return t.fieldTypeCreatedTime
    case 'lastModifiedTime':
      return t.fieldTypeLastModifiedTime
    case 'createdBy':
      return t.fieldTypeCreatedBy
    case 'lastModifiedBy':
      return t.fieldTypeLastModifiedBy
    case 'link':
      return t.fieldTypeLink
    default:
      return type
  }
}

function FieldTypeLucideIcon({ type }: { type: string }) {
  return <FieldTypeIcon type={type} />
}

function getCopy(locale: Locale) {
  if (locale === 'de') {
    return {
      editFieldTitle: 'Feld bearbeiten',
      searchTypesPlaceholder: 'Feldtypen durchsuchen…',
      searchTypesLabel: 'Feldtyp suchen',
      noMatchingTypes: 'Keine passenden Feldtypen gefunden.',
      configuration: 'Konfiguration',
      numberFormat: 'Zahlenformat',
      formatInteger: 'Ganzzahl',
      formatDecimal: 'Dezimalzahl',
      formatPercent: 'Prozent',
      formatCurrency: 'Währung',
      precision: 'Nachkommastellen',
      currency: 'Währung (ISO-Code)',
      options: 'Auswahloptionen',

      validationAndDefaults: 'Validierung & Standardwert',
      requiredLabel: 'Pflichtfeld',
      uniqueLabel: 'Eindeutige Werte',
      defaultValue: 'Standardwert',
      noneOption: 'Kein Standardwert',
      trueOption: 'Wahr',
      falseOption: 'Falsch',
      savedOptionsHint: 'Standardwerte für neue Optionen können nach dem Speichern gewählt werden.',
      invalidNumberDefault: 'Der Standardwert muss eine gültige Zahl sein.',
      invalidCurrency: 'Bitte einen 3-stelligen Währungscode angeben (z. B. EUR).',
      duplicateOption: 'Zwei Optionen dürfen nicht denselben Namen haben.',
      emptyOption: 'Jede Option benötigt einen Namen.',
      emptyFieldName: 'Bitte einen Feldnamen eingeben.',
      linkTargetTable: 'Zieltabelle',
      linkTargetRequired: 'Bitte die Tabelle wählen, deren Einträge dieses Feld verknüpft.',
      linkThisTable: 'diese Tabelle',
      linkRelation: 'Kardinalität',
      linkRelationOneToMany: '1:n: Jeder verknüpfte Eintrag gehört zu genau einem Eintrag',
      linkRelationManyToMany: 'n:m: Ein verknüpfter Eintrag kann zu mehreren Einträgen gehören',
      linkDeleteBehavior: 'Wenn ein verknüpfter Eintrag gelöscht wird',
      linkDeleteClear: 'Die Verknüpfung wird aus diesem Eintrag entfernt',
      linkDeleteBlock: 'Das Löschen wird verhindert',
    }
  }
  return {
    editFieldTitle: 'Edit field',
    searchTypesPlaceholder: 'Filter field types…',
    searchTypesLabel: 'Search field types',
    noMatchingTypes: 'No matching field types.',
    configuration: 'Configuration',
    numberFormat: 'Number format',
    formatInteger: 'Integer',
    formatDecimal: 'Decimal',
    formatPercent: 'Percent',
    formatCurrency: 'Currency',
    precision: 'Decimal places',
    currency: 'Currency (ISO code)',
    options: 'Choices',

    validationAndDefaults: 'Validation & Defaults',
    requiredLabel: 'Required',
    uniqueLabel: 'Unique values',
    defaultValue: 'Default value',
    noneOption: 'None',
    trueOption: 'True',
    falseOption: 'False',
    savedOptionsHint: 'Default value can be chosen after options are saved.',
    invalidNumberDefault: 'Default value must be a valid number.',
    invalidCurrency: 'Enter a 3-letter currency ISO code (e.g. EUR).',
    duplicateOption: 'Two options cannot have the same name.',
    emptyOption: 'Every option must have a name.',
    emptyFieldName: 'Please enter a field name.',
    linkTargetTable: 'Target table',
    linkTargetRequired: 'Choose the table whose records this field links to.',
    linkThisTable: 'this table',
    linkRelation: 'Cardinality',
    linkRelationOneToMany: 'One-to-many: each linked record belongs to one record',
    linkRelationManyToMany: 'Many-to-many: a linked record can belong to several records',
    linkDeleteBehavior: 'When a linked record is deleted',
    linkDeleteClear: 'Remove the link from this record',
    linkDeleteBlock: 'Block the deletion',
  }
}

function parseNumberFormat(options?: Record<string, unknown>): NumberFormat {
  const fmt = options?.format
  if (fmt === 'decimal' || fmt === 'percent' || fmt === 'currency') return fmt
  return 'integer'
}

function parseNumberPrecision(options?: Record<string, unknown>, format?: NumberFormat): number {
  if (format === 'integer') return 0
  if (typeof options?.precision === 'number' && Number.isFinite(options.precision)) {
    return Math.max(0, Math.min(10, Math.floor(options.precision)))
  }
  return 2
}

function parseNumberCurrency(options?: Record<string, unknown>): string {
  if (typeof options?.currency === 'string' && /^[A-Za-z]{3}$/.test(options.currency.trim())) {
    return options.currency.trim().toUpperCase()
  }
  return 'EUR'
}

function parseRatingIcon(options?: Record<string, unknown>): RatingIcon {
  const icon = options?.icon
  if (icon === 'heart' || icon === 'thumbsUp' || icon === 'flag' || icon === 'flame') {
    return icon
  }
  return 'star'
}

function parseRatingMax(options?: Record<string, unknown>): number {
  if (typeof options?.max === 'number' && Number.isFinite(options.max)) {
    return Math.max(1, Math.min(10, Math.floor(options.max)))
  }
  return 5
}

function parseLinkOptions(options?: Record<string, unknown>): LinkOptions {
  return {
    targetTableId: typeof options?.targetTableId === 'string' ? options.targetTableId : '',
    relation: options?.relation === 'oneToMany' ? 'oneToMany' : 'manyToMany',
    deleteBehavior: options?.deleteBehavior === 'blockDelete' ? 'blockDelete' : 'clearReference',
  }
}

function parseInitialSelectOptions(
  options: Record<string, unknown> | undefined,
  nextKey: () => string,
): SelectOptionDraft[] {
  const raw = options?.options
  if (!Array.isArray(raw)) return []
  const out: SelectOptionDraft[] = []
  for (const item of raw) {
    if (typeof item !== 'object' || item === null) continue
    const rec = item as Record<string, unknown>
    if (typeof rec.name !== 'string') continue
    const id = typeof rec.id === 'string' && rec.id ? rec.id : undefined
    const rawColor =
      typeof rec.color === 'string' && /^#[0-9a-fA-F]{6}$/.test(rec.color)
        ? rec.color.toLowerCase()
        : ''
    out.push({
      key: id ?? nextKey(),
      ...(id ? { id } : {}),
      name: rec.name,
      color: rawColor,
    })
  }
  return out
}

function toDateTimeLocal(raw: unknown): string {
  if (typeof raw !== 'string' || !raw) return ''
  const date = new Date(raw)
  if (Number.isNaN(date.getTime())) return ''
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`
}

function formatInitialDefaultInput(type: string, value: unknown): string {
  if (value === undefined || value === null) return ''
  switch (type) {
    case 'number':
      if (typeof value === 'number' || typeof value === 'string') {
        return numberToText(value)
      }
      return ''
    case 'checkbox':
      if (typeof value === 'boolean') return value ? 'true' : 'false'
      return ''
    case 'rating':
      if (typeof value === 'number' && Number.isFinite(value)) return String(Math.floor(value))
      return ''
    case 'date':
      return typeof value === 'string' ? value.slice(0, 10) : ''
    case 'dateTime':
      return toDateTimeLocal(value)
    default:
      return typeof value === 'string' ? value : ''
  }
}

function formatInitialMultiDefault(value: unknown): string[] {
  if (!Array.isArray(value)) return []
  return value.filter((item): item is string => typeof item === 'string' && item.length > 0)
}

function hasExistingDefault(value: unknown): boolean {
  if (value === undefined || value === null) return false
  if (Array.isArray(value)) return value.length > 0
  if (typeof value === 'string') return value.length > 0
  return true
}

export function FieldModal({
  open,
  mode,
  initialField,
  users = [],
  fields = NO_FIELDS,
  linkFields = [],
  loadTargetFields,
  tables = [],
  tableId,
  pending = false,
  error = null,
  onMerge,
  merging = false,
  conversion,
  dependencyPreview,
  onClose,
  onSubmit,
}: FieldModalProps) {
  const { locale, t } = useI18n()
  const copy = useMemo(() => getCopy(locale), [locale])

  const keyCounterRef = useRef(0)
  const nextOptionKey = useCallback(() => {
    keyCounterRef.current += 1
    return `opt-${keyCounterRef.current}`
  }, [])

  const [conversionOpen, setConversionOpen] = useState(false)
  const [name, setName] = useState('')
  const [selectedType, setSelectedType] = useState<string>('text')
  const [description, setDescription] = useState('')
  const [typeQuery, setTypeQuery] = useState('')
  const [lookupLink, setLookupLink] = useState('')
  const [lookupTarget, setLookupTarget] = useState('')
  const [lookupMode, setLookupMode] = useState('first')
  const [targetFields, setTargetFields] = useState<readonly { id: string; name: string }[]>([])
  const targetTableId = linkFields.find((field) => field.id === lookupLink)?.targetTableId

  useEffect(() => {
    let active = true
    setTargetFields([])
    if (targetTableId && loadTargetFields) {
      void loadTargetFields(targetTableId)
        .then((fields) => {
          if (active) setTargetFields(fields)
        })
        .catch(() => {
          if (active) setTargetFields([])
        })
    }
    return () => {
      active = false
    }
  }, [targetTableId, loadTargetFields])

  const [numberFormat, setNumberFormat] = useState<NumberFormat>('integer')
  const [numberPrecision, setNumberPrecision] = useState(0)
  const [numberCurrency, setNumberCurrency] = useState('EUR')
  const [richText, setRichText] = useState(false)
  const [ratingMax, setRatingMax] = useState(5)
  const [ratingIcon, setRatingIcon] = useState<RatingIcon>('star')
  const [formula, setFormula] = useState('')

  // The form is filled in when the modal opens or is pointed at another field,
  // not each time the page reads the table again: a refresh while the modal is
  // open (the merge of options makes one) would otherwise put the stale field
  // back over what the member did and send options the server no longer holds.
  const fieldsRef = useRef(fields)
  fieldsRef.current = fields

  const [selectOptions, setSelectOptions] = useState<SelectOptionDraft[]>([])
  const [expectedOptions, setExpectedOptions] = useState<Record<string, unknown>>()

  const [linkTarget, setLinkTarget] = useState('')
  const [linkRelation, setLinkRelation] = useState<LinkRelation>('manyToMany')
  const [linkDeleteBehavior, setLinkDeleteBehavior] = useState<LinkDeleteBehavior>('clearReference')

  const [required, setRequired] = useState(false)
  const [unique, setUnique] = useState(false)
  const [defaultInput, setDefaultInput] = useState('')
  const [defaultMultiIds, setDefaultMultiIds] = useState<string[]>([])
  const [hadInitialDefault, setHadInitialDefault] = useState(false)
  const [localError, setLocalError] = useState<string | null>(null)

  const searchId = useId()
  const nameId = useId()
  const descId = useId()
  const numberFormatId = useId()
  const numberPrecisionId = useId()
  const numberCurrencyId = useId()
  const ratingMaxId = useId()
  const ratingIconId = useId()
  const defaultValueId = useId()
  const linkTargetId = useId()
  const linkRelationId = useId()
  const linkDeleteBehaviorId = useId()

  useEffect(() => {
    if (!open) return
    setConversionOpen(false)
    const fieldType = mode === 'edit' && initialField ? initialField.type : 'text'
    const opts = mode === 'edit' ? initialField?.options : undefined
    const fmt = parseNumberFormat(opts)
    setLookupLink(typeof opts?.linkFieldId === 'string' ? opts.linkFieldId : '')
    setLookupTarget(typeof opts?.targetFieldId === 'string' ? opts.targetFieldId : '')
    setLookupMode(typeof opts?.mode === 'string' ? opts.mode : 'first')

    setName(mode === 'edit' && initialField ? initialField.name : '')
    setSelectedType(fieldType)
    setDescription(mode === 'edit' && initialField?.description ? initialField.description : '')
    setTypeQuery('')

    setNumberFormat(fmt)
    setNumberPrecision(parseNumberPrecision(opts, fmt))
    setNumberCurrency(parseNumberCurrency(opts))
    setRichText(Boolean(opts?.richText))
    setRatingMax(parseRatingMax(opts))
    setRatingIcon(parseRatingIcon(opts))
    setFormula(
      typeof opts?.formula === 'string'
        ? opts.formula.replace(/\{([0-9a-f-]{36})\}/gi, (match, id: string) => {
            const field = fieldsRef.current.find((item) => item.id === id)
            return field ? `{${field.name}}` : match
          })
        : '',
    )

    setSelectOptions(parseInitialSelectOptions(opts, nextOptionKey))
    setExpectedOptions(opts)

    const link = parseLinkOptions(opts)
    setLinkTarget(link.targetTableId)
    setLinkRelation(link.relation)
    setLinkDeleteBehavior(link.deleteBehavior)

    setRequired(mode === 'edit' ? Boolean(initialField?.required) : false)
    setUnique(mode === 'edit' ? Boolean(initialField?.unique) : false)

    const initialDefault = mode === 'edit' ? initialField?.defaultValue : undefined
    setDefaultInput(formatInitialDefaultInput(fieldType, initialDefault))
    setDefaultMultiIds(fieldType === 'multiSelect' ? formatInitialMultiDefault(initialDefault) : [])
    setHadInitialDefault(mode === 'edit' && hasExistingDefault(initialDefault))
    setLocalError(null)
  }, [open, mode, initialField, nextOptionKey])

  const filteredCategories = useMemo(() => {
    const q = typeQuery.trim().toLowerCase()
    return FIELD_CATEGORIES.map((cat) => {
      const catName = locale === 'de' ? cat.de : cat.en
      const items = FIELD_TYPE_CATALOG.filter((meta) => {
        if (meta.category !== cat.key) return false
        if (!q) return true
        const label = fieldTypeLabel(meta.type, t).toLowerCase()
        return (
          label.includes(q) ||
          meta.type.toLowerCase().includes(q) ||
          meta.keywords.toLowerCase().includes(q) ||
          catName.toLowerCase().includes(q)
        )
      })
      return { key: cat.key, label: catName, items }
    }).filter((group) => group.items.length > 0)
  }, [typeQuery, locale, t])

  const isReadOnlyType =
    READ_ONLY_TYPES.has(selectedType) || (mode === 'edit' && Boolean(initialField?.readOnly))
  const supportsUnique =
    !isReadOnlyType &&
    selectedType !== 'checkbox' &&
    selectedType !== 'multiSelect' &&
    selectedType !== 'link'
  // A link has no default value: it names records that exist.
  const supportsDefault = !isReadOnlyType && selectedType !== 'link'
  const isLink = selectedType === 'link'

  const handleSelectType = (nextType: FieldTypeId) => {
    if (nextType === selectedType) return
    setSelectedType(nextType)
    if (nextType === 'rollup') setLookupMode('count')
    if (nextType === 'lookup') setLookupMode('first')
    if (nextType === 'link' && tables.length === 1 && tables[0]) setLinkTarget(tables[0].id)
    setLocalError(null)
    setDefaultInput('')
    setDefaultMultiIds([])
    if (
      nextType === 'checkbox' ||
      nextType === 'multiSelect' ||
      nextType === 'link' ||
      READ_ONLY_TYPES.has(nextType)
    ) {
      setUnique(false)
    }
    if (READ_ONLY_TYPES.has(nextType)) {
      setRequired(false)
    }
  }

  const handleSelectOptionsChange = (next: SelectOptionDraft[]) => {
    const ids = new Set(next.map((opt) => opt.id))
    setSelectOptions(next)
    setLocalError(null)
    if (selectedType === 'singleSelect' && defaultInput && !ids.has(defaultInput)) {
      setDefaultInput('')
    }
    if (selectedType === 'multiSelect') {
      setDefaultMultiIds((prev) => prev.filter((id) => ids.has(id)))
    }
  }

  const handleMergeOptions = async (sourceIds: string[], targetId: string) => {
    if (!onMerge) return
    const savedOptions = await onMerge(sourceIds, targetId, expectedOptions)
    const sources = new Set(sourceIds)
    setExpectedOptions(savedOptions)
    setSelectOptions((prev) => prev.filter((opt) => !opt.id || !sources.has(opt.id)))
    if (selectedType === 'singleSelect') {
      setDefaultInput((prev) => (sources.has(prev) ? targetId : prev))
    } else {
      setDefaultMultiIds((prev) => [
        ...new Set(prev.map((id) => (sources.has(id) ? targetId : id))),
      ])
    }
    setLocalError(null)
  }

  const buildOptions = (): Record<string, unknown> | undefined => {
    switch (selectedType) {
      case 'formula':
        return { formula }
      case 'lookup':
      case 'rollup':
        return { linkFieldId: lookupLink, targetFieldId: lookupTarget, mode: lookupMode }
      case 'number':
        if (numberFormat === 'integer') {
          return { format: 'integer', precision: 0 }
        }
        if (numberFormat === 'currency') {
          return {
            format: 'currency',
            precision: numberPrecision,
            currency: numberCurrency,
          }
        }
        return { format: numberFormat, precision: numberPrecision }
      case 'longText':
        if (richText) return { richText: true }
        if (mode === 'edit' && initialField?.options?.richText) return { richText: false }
        return undefined
      case 'rating':
        return { max: ratingMax, icon: ratingIcon }
      case 'link':
        return {
          targetTableId: linkTarget,
          relation: linkRelation,
          deleteBehavior: linkDeleteBehavior,
        }
      case 'singleSelect':
      case 'multiSelect':
        return {
          options: selectOptions.map((opt) => ({
            ...(opt.id ? { id: opt.id } : {}),
            name: opt.name.trim(),
            color: opt.color,
          })),
        }
      default:
        return undefined
    }
  }

  const parseDefaultForSubmit = (): {
    valid: boolean
    hasValue: boolean
    value?: unknown
  } => {
    if (isReadOnlyType || selectedType === 'link') {
      return { valid: true, hasValue: false }
    }
    if (selectedType === 'multiSelect') {
      if (defaultMultiIds.length === 0) {
        return { valid: true, hasValue: false }
      }
      return { valid: true, hasValue: true, value: defaultMultiIds }
    }
    const trimmed = defaultInput.trim()
    if (!trimmed) {
      return { valid: true, hasValue: false }
    }
    switch (selectedType) {
      case 'number':
        try {
          return { valid: true, hasValue: true, value: numberFromText(trimmed) }
        } catch {
          setLocalError(copy.invalidNumberDefault)
          return { valid: false, hasValue: false }
        }
      case 'checkbox':
        if (trimmed === 'true') return { valid: true, hasValue: true, value: true }
        if (trimmed === 'false') return { valid: true, hasValue: true, value: false }
        return { valid: true, hasValue: false }
      case 'rating': {
        const parsed = Number(trimmed)
        if (!Number.isInteger(parsed) || parsed < 1 || parsed > ratingMax) {
          return { valid: true, hasValue: false }
        }
        return { valid: true, hasValue: true, value: parsed }
      }
      case 'dateTime': {
        const dt = new Date(trimmed)
        if (Number.isNaN(dt.getTime())) {
          return { valid: true, hasValue: false }
        }
        return { valid: true, hasValue: true, value: dt.toISOString() }
      }
      default:
        return { valid: true, hasValue: true, value: trimmed }
    }
  }

  const waitingForImpact = Boolean(
    dependencyPreview && (dependencyPreview.isFetching || !dependencyPreview.data),
  )
  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault()
    if (pending || merging || waitingForImpact || dependencyPreview?.error) return
    const trimmedName = name.trim()
    if (!trimmedName) {
      setLocalError(copy.emptyFieldName)
      return
    }

    if (selectedType === 'number' && numberFormat === 'currency') {
      if (!/^[A-Z]{3}$/.test(numberCurrency)) {
        setLocalError(copy.invalidCurrency)
        return
      }
    }

    if (selectedType === 'link' && !linkTarget) {
      setLocalError(copy.linkTargetRequired)
      return
    }

    if (selectedType === 'singleSelect' || selectedType === 'multiSelect') {
      const seenNames = new Set<string>()
      for (const opt of selectOptions) {
        const optName = opt.name.trim()
        if (!optName) {
          setLocalError(copy.emptyOption)
          return
        }
        const key = optName.toLowerCase()
        if (seenNames.has(key)) {
          setLocalError(copy.duplicateOption)
          return
        }
        seenNames.add(key)
      }
    }

    const parsedDefault = parseDefaultForSubmit()
    if (!parsedDefault.valid) return

    setLocalError(null)
    const payload: FieldModalSubmit = {
      name: trimmedName,
      type: selectedType,
      description: description.trim(),
      required: isReadOnlyType ? false : required,
      unique: supportsUnique ? unique : false,
    }

    const builtOptions = buildOptions()
    if (builtOptions !== undefined) {
      payload.options = builtOptions
      if (mode === 'edit' && (selectedType === 'singleSelect' || selectedType === 'multiSelect')) {
        payload.expectedOptions = expectedOptions
      }
    }

    if (parsedDefault.hasValue) {
      payload.defaultValue = parsedDefault.value
    } else if (mode === 'edit' && hadInitialDefault) {
      payload.clearDefault = true
    }

    await onSubmit(payload)
  }

  const savedSelectOptions = useMemo(
    () => selectOptions.filter((opt): opt is SelectOptionDraft & { id: string } => Boolean(opt.id)),
    [selectOptions],
  )

  const conversionTargets = initialField?.conversionTargets ?? []
  const displayError = localError ?? error
  const modalTitle = mode === 'edit' ? copy.editFieldTitle : t.createFieldTitle

  const inputClassName =
    'w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-2 text-sm text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]'

  if (conversionOpen && conversion) {
    return (
      <Modal
        open={open}
        onClose={onClose}
        title={t.fieldConversionChange}
        closeLabel={t.close}
        maxWidthClass="max-w-2xl"
      >
        <FieldConversion
          targets={conversionTargets}
          typeLabel={(type) => fieldTypeLabel(type, t)}
          actions={conversion}
          onBack={() => setConversionOpen(false)}
        />
      </Modal>
    )
  }

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={modalTitle}
      closeLabel={t.close}
      maxWidthClass="max-w-2xl"
    >
      <form onSubmit={handleSubmit} className="space-y-4">
        {displayError ? (
          <div
            role="alert"
            className="rounded-lg border border-[var(--db-danger)]/30 bg-[var(--db-danger-soft)] px-3 py-2 text-sm text-[var(--db-danger)]"
          >
            {displayError}
          </div>
        ) : null}

        <div className="max-h-[70vh] space-y-4 overflow-y-auto pr-1">
          {/* Name & Description */}
          <div className="grid gap-3 sm:grid-cols-2">
            <div>
              <label htmlFor={nameId} className="mb-1.5 block text-sm font-medium">
                {t.fieldName}
              </label>
              <input
                id={nameId}
                type="text"
                required
                maxLength={120}
                value={name}
                onChange={(e) => setName(e.target.value)}
                className={inputClassName}
              />
            </div>

            <div>
              <label htmlFor={descId} className="mb-1.5 block text-sm font-medium">
                {t.fieldDescription}
              </label>
              <input
                id={descId}
                type="text"
                maxLength={2000}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                className={inputClassName}
              />
            </div>
          </div>

          {/* Field Type Picker (create) or Read-Only Type Badge (edit) */}
          {mode === 'create' ? (
            <section className="space-y-2.5 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-sm font-medium text-[var(--db-text)]">{t.fieldType}</span>
                <div className="relative min-w-48 flex-1 sm:max-w-64">
                  <label htmlFor={searchId} className="sr-only">
                    {copy.searchTypesLabel}
                  </label>
                  <Search
                    aria-hidden="true"
                    className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--db-text-muted)]"
                  />
                  <input
                    id={searchId}
                    type="search"
                    value={typeQuery}
                    onChange={(e) => setTypeQuery(e.target.value)}
                    placeholder={copy.searchTypesPlaceholder}
                    className="w-full rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] py-1.5 pl-8 pr-3 text-xs text-[var(--db-text)] placeholder:text-[var(--db-text-muted)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
                  />
                </div>
              </div>

              {filteredCategories.length === 0 ? (
                <p className="py-4 text-center text-xs text-[var(--db-text-muted)]">
                  {copy.noMatchingTypes}
                </p>
              ) : (
                <div className="max-h-56 space-y-3 overflow-y-auto pr-1">
                  {filteredCategories.map((group) => (
                    <fieldset key={group.key} className="space-y-1.5">
                      <legend className="text-[11px] font-semibold uppercase tracking-wider text-[var(--db-text-muted)]">
                        {group.label}
                      </legend>
                      <div className="grid grid-cols-2 gap-1.5 sm:grid-cols-3">
                        {group.items.map((meta) => {
                          const active = selectedType === meta.type
                          return (
                            <button
                              key={meta.type}
                              type="button"
                              aria-pressed={active}
                              onClick={() => handleSelectType(meta.type)}
                              className={`flex items-center gap-2 rounded-lg border px-2.5 py-2 text-left text-xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)] ${
                                active
                                  ? 'border-[var(--db-accent)] bg-[var(--db-accent-soft)] text-[var(--db-text)]'
                                  : 'border-[var(--db-border)] bg-[var(--db-surface)] text-[var(--db-text)] hover:bg-[var(--db-surface-hover)]'
                              }`}
                            >
                              <FieldTypeLucideIcon type={meta.type} />
                              <span className="truncate">{fieldTypeLabel(meta.type, t)}</span>
                            </button>
                          )
                        })}
                      </div>
                    </fieldset>
                  ))}
                </div>
              )}
            </section>
          ) : (
            <div className="flex items-center justify-between rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] px-3 py-2">
              <span className="text-xs font-medium text-[var(--db-text-muted)]">{t.fieldType}</span>
              <div className="flex items-center gap-2">
                <span className="inline-flex items-center gap-1.5 rounded-md border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1 text-xs font-medium text-[var(--db-text)]">
                  <FieldTypeLucideIcon type={selectedType} />
                  <span>{fieldTypeLabel(selectedType, t)}</span>
                </span>
                {conversion && conversionTargets.length > 0 ? (
                  <button
                    type="button"
                    disabled={pending || merging}
                    className="rounded-md px-2.5 py-1 text-xs font-medium text-[var(--db-accent)] hover:bg-[var(--db-accent-soft)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)] disabled:opacity-60"
                    onClick={() => setConversionOpen(true)}
                  >
                    {t.fieldConversionChange}
                  </button>
                ) : null}
              </div>
            </div>
          )}

          {/* Type-Specific Configuration */}
          {selectedType === 'formula' ? (
            <section className="space-y-2 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
              <label htmlFor="field-formula" className="block text-xs font-medium">
                Formula
              </label>
              <textarea
                id="field-formula"
                className={inputClassName}
                value={formula}
                onChange={(e) => setFormula(e.target.value)}
                aria-invalid={Boolean(error)}
                aria-describedby={error ? 'formula-error' : undefined}
              />
              <p className="text-xs text-[var(--db-text-muted)]">
                Reference a field by name, for example {'{Price}'} * 2.
              </p>
              {error ? (
                <p id="formula-error" role="alert" className="text-sm text-red-600">
                  {error}
                </p>
              ) : null}
            </section>
          ) : null}
          {selectedType === 'lookup' || selectedType === 'rollup' ? (
            <section className="space-y-3 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
              <label className="block text-xs font-medium">
                {locale === 'de' ? 'Verknüpfungsfeld' : 'Link field'}
                <select
                  value={lookupLink}
                  onChange={(event) => {
                    setLookupLink(event.target.value)
                    setLookupTarget('')
                  }}
                  className="mt-1 block w-full rounded border p-2"
                >
                  <option value="">{locale === 'de' ? 'Feld auswählen' : 'Choose a field'}</option>
                  {linkFields.map((field) => (
                    <option key={field.id} value={field.id}>
                      {field.name}
                    </option>
                  ))}
                </select>
              </label>
              <label className="block text-xs font-medium">
                {locale === 'de' ? 'Zielfeld' : 'Target field'}
                <select
                  value={lookupTarget}
                  onChange={(event) => setLookupTarget(event.target.value)}
                  className="mt-1 block w-full rounded border p-2"
                >
                  <option value="">{locale === 'de' ? 'Feld auswählen' : 'Choose a field'}</option>
                  {targetFields.map((field) => (
                    <option key={field.id} value={field.id}>
                      {field.name}
                    </option>
                  ))}
                </select>
              </label>
              <label className="block text-xs font-medium">
                {locale === 'de' ? 'Ergebnis' : 'Result'}
                <select
                  value={lookupMode}
                  onChange={(event) => setLookupMode(event.target.value)}
                  className="mt-1 block w-full rounded border p-2"
                >
                  {selectedType === 'lookup' ? (
                    <>
                      <option value="first">{locale === 'de' ? 'Erster Wert' : 'First'}</option>
                      <option value="last">{locale === 'de' ? 'Letzter Wert' : 'Last'}</option>
                      <option value="count">{locale === 'de' ? 'Anzahl' : 'Count'}</option>
                      <option value="join">{locale === 'de' ? 'Verbinden' : 'Join'}</option>
                    </>
                  ) : (
                    <>
                      <option value="count">{locale === 'de' ? 'Anzahl' : 'Count'}</option>
                      <option value="sum">{locale === 'de' ? 'Summe' : 'Sum'}</option>
                      <option value="average">
                        {locale === 'de' ? 'Durchschnitt' : 'Average'}
                      </option>
                      <option value="min">Minimum</option>
                      <option value="max">Maximum</option>
                      <option value="all">{locale === 'de' ? 'Alle' : 'All'}</option>
                      <option value="any">{locale === 'de' ? 'Mindestens einer' : 'Any'}</option>
                      <option value="concat">
                        {locale === 'de' ? 'Verbinden' : 'Concatenate'}
                      </option>
                      <option value="uniqueCount">
                        {locale === 'de' ? 'Eindeutige Anzahl' : 'Unique count'}
                      </option>
                    </>
                  )}
                </select>
              </label>
            </section>
          ) : null}
          {selectedType === 'number' ? (
            <section className="space-y-3 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
              <h2 className="text-xs font-semibold uppercase tracking-wider text-[var(--db-text-muted)]">
                {copy.configuration}
              </h2>
              <div className="grid gap-3 sm:grid-cols-2">
                <div>
                  <label htmlFor={numberFormatId} className="mb-1 block text-xs font-medium">
                    {copy.numberFormat}
                  </label>
                  <select
                    id={numberFormatId}
                    value={numberFormat}
                    onChange={(e) => {
                      const next = e.target.value as NumberFormat
                      setNumberFormat(next)
                      if (next === 'integer') {
                        setNumberPrecision(0)
                      } else if (numberFormat === 'integer' && numberPrecision === 0) {
                        setNumberPrecision(2)
                      }
                    }}
                    className={inputClassName}
                  >
                    <option value="integer">{copy.formatInteger}</option>
                    <option value="decimal">{copy.formatDecimal}</option>
                    <option value="percent">{copy.formatPercent}</option>
                    <option value="currency">{copy.formatCurrency}</option>
                  </select>
                </div>

                {numberFormat !== 'integer' ? (
                  <div>
                    <label htmlFor={numberPrecisionId} className="mb-1 block text-xs font-medium">
                      {copy.precision}
                    </label>
                    <input
                      id={numberPrecisionId}
                      type="number"
                      min={0}
                      max={10}
                      step={1}
                      value={numberPrecision}
                      onChange={(e) => {
                        const val = Number.parseInt(e.target.value, 10)
                        setNumberPrecision(Number.isNaN(val) ? 0 : Math.max(0, Math.min(10, val)))
                      }}
                      className={inputClassName}
                    />
                  </div>
                ) : null}
              </div>

              {numberFormat === 'currency' ? (
                <div className="space-y-1.5">
                  <label htmlFor={numberCurrencyId} className="block text-xs font-medium">
                    {copy.currency}
                  </label>
                  <div className="flex flex-wrap items-center gap-2">
                    <input
                      id={numberCurrencyId}
                      type="text"
                      maxLength={3}
                      value={numberCurrency}
                      onChange={(e) =>
                        setNumberCurrency(
                          e.target.value
                            .toUpperCase()
                            .replace(/[^A-Z]/g, '')
                            .slice(0, 3),
                        )
                      }
                      className="w-24 rounded-lg border border-[var(--db-border)] bg-[var(--db-bg)] px-3 py-1.5 font-mono text-sm uppercase text-[var(--db-text)] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)]"
                    />
                    <div className="flex flex-wrap gap-1.5">
                      {CURRENCY_PRESETS.map((code) => (
                        <button
                          key={code}
                          type="button"
                          aria-pressed={numberCurrency === code}
                          onClick={() => setNumberCurrency(code)}
                          className={`rounded-md border px-2 py-1 text-xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-[var(--db-accent)] ${
                            numberCurrency === code
                              ? 'border-[var(--db-accent)] bg-[var(--db-accent-soft)] text-[var(--db-text)]'
                              : 'border-[var(--db-border)] bg-[var(--db-surface)] text-[var(--db-text-muted)] hover:bg-[var(--db-surface-hover)] hover:text-[var(--db-text)]'
                          }`}
                        >
                          {code}
                        </button>
                      ))}
                    </div>
                  </div>
                </div>
              ) : null}
            </section>
          ) : null}

          {selectedType === 'longText' ? (
            <section className="rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
              <label className="flex cursor-pointer items-center gap-2 text-sm text-[var(--db-text)]">
                <input
                  type="checkbox"
                  checked={richText}
                  onChange={(e) => setRichText(e.target.checked)}
                  className="h-4 w-4 rounded accent-[var(--db-accent)]"
                />
                <span>{t.fieldRichTextToggle}</span>
              </label>
            </section>
          ) : null}

          {selectedType === 'rating' ? (
            <section className="space-y-3 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
              <h2 className="text-xs font-semibold uppercase tracking-wider text-[var(--db-text-muted)]">
                {copy.configuration}
              </h2>
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label htmlFor={ratingMaxId} className="mb-1 block text-xs font-medium">
                    {t.fieldRatingMax}
                  </label>
                  <input
                    id={ratingMaxId}
                    type="number"
                    min={1}
                    max={10}
                    step={1}
                    value={ratingMax}
                    onChange={(e) => {
                      const val = Number.parseInt(e.target.value, 10)
                      const nextMax = Number.isNaN(val) ? 5 : Math.max(1, Math.min(10, val))
                      setRatingMax(nextMax)
                      const currentDefault = Number(defaultInput)
                      if (
                        defaultInput &&
                        Number.isFinite(currentDefault) &&
                        currentDefault > nextMax
                      ) {
                        setDefaultInput('')
                      }
                    }}
                    className={inputClassName}
                  />
                </div>

                <div>
                  <label htmlFor={ratingIconId} className="mb-1 block text-xs font-medium">
                    {t.fieldRatingIcon}
                  </label>
                  <select
                    id={ratingIconId}
                    value={ratingIcon}
                    onChange={(e) => setRatingIcon(e.target.value as RatingIcon)}
                    className={inputClassName}
                  >
                    <option value="star">Star</option>
                    <option value="heart">Heart</option>
                    <option value="thumbsUp">Thumbs up</option>
                    <option value="flag">Flag</option>
                    <option value="flame">Flame</option>
                  </select>
                </div>
              </div>
            </section>
          ) : null}

          {isLink ? (
            <section className="space-y-3 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
              <h2 className="text-xs font-semibold uppercase tracking-wider text-[var(--db-text-muted)]">
                {copy.configuration}
              </h2>
              <div>
                <label htmlFor={linkTargetId} className="mb-1 block text-xs font-medium">
                  {copy.linkTargetTable}
                </label>
                <select
                  id={linkTargetId}
                  required
                  value={linkTarget}
                  onChange={(e) => {
                    setLinkTarget(e.target.value)
                    setLocalError(null)
                  }}
                  className={inputClassName}
                >
                  <option value="" disabled>
                    {copy.linkTargetRequired}
                  </option>
                  {tables.map((table) => (
                    <option key={table.id} value={table.id}>
                      {table.name}
                      {table.id === tableId ? ` (${copy.linkThisTable})` : ''}
                    </option>
                  ))}
                  {linkTarget && !tables.some((table) => table.id === linkTarget) ? (
                    <option value={linkTarget}>{copy.linkTargetRequired}</option>
                  ) : null}
                </select>
              </div>
              <div>
                <label htmlFor={linkRelationId} className="mb-1 block text-xs font-medium">
                  {copy.linkRelation}
                </label>
                <select
                  id={linkRelationId}
                  value={linkRelation}
                  onChange={(e) => setLinkRelation(e.target.value as LinkRelation)}
                  className={inputClassName}
                >
                  <option value="manyToMany">{copy.linkRelationManyToMany}</option>
                  <option value="oneToMany">{copy.linkRelationOneToMany}</option>
                </select>
              </div>
              <div>
                <label htmlFor={linkDeleteBehaviorId} className="mb-1 block text-xs font-medium">
                  {copy.linkDeleteBehavior}
                </label>
                <select
                  id={linkDeleteBehaviorId}
                  value={linkDeleteBehavior}
                  onChange={(e) => setLinkDeleteBehavior(e.target.value as LinkDeleteBehavior)}
                  className={inputClassName}
                >
                  <option value="clearReference">{copy.linkDeleteClear}</option>
                  <option value="blockDelete">{copy.linkDeleteBlock}</option>
                </select>
              </div>
            </section>
          ) : null}

          {selectedType === 'singleSelect' || selectedType === 'multiSelect' ? (
            <section className="space-y-3 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
              <h2 className="text-xs font-semibold uppercase tracking-wider text-[var(--db-text-muted)]">
                {copy.options}
              </h2>

              <SelectOptionManager
                options={selectOptions}
                onChange={handleSelectOptionsChange}
                onMerge={onMerge && handleMergeOptions}
                merging={merging}
                saving={pending}
              />
            </section>
          ) : null}

          {/* Validation & Defaults (hidden for read-only/system types) */}
          {!isReadOnlyType ? (
            <section className="space-y-3 rounded-xl border border-[var(--db-border)] bg-[var(--db-surface-subtle)] p-3">
              <h2 className="text-xs font-semibold uppercase tracking-wider text-[var(--db-text-muted)]">
                {copy.validationAndDefaults}
              </h2>

              <div className="flex flex-wrap gap-4">
                <label className="flex cursor-pointer items-center gap-2 text-sm text-[var(--db-text)]">
                  <input
                    type="checkbox"
                    checked={required}
                    onChange={(e) => setRequired(e.target.checked)}
                    className="h-4 w-4 rounded accent-[var(--db-accent)]"
                  />
                  <span>{copy.requiredLabel}</span>
                </label>

                {supportsUnique ? (
                  <label className="flex cursor-pointer items-center gap-2 text-sm text-[var(--db-text)]">
                    <input
                      type="checkbox"
                      checked={unique}
                      onChange={(e) => setUnique(e.target.checked)}
                      className="h-4 w-4 rounded accent-[var(--db-accent)]"
                    />
                    <span>{copy.uniqueLabel}</span>
                  </label>
                ) : null}
              </div>

              {!supportsDefault ? null : selectedType === 'multiSelect' ? (
                <fieldset className="space-y-1.5">
                  <legend className="mb-1 block text-xs font-medium">{copy.defaultValue}</legend>
                  {savedSelectOptions.length > 0 ? (
                    <div className="flex flex-wrap gap-2">
                      {savedSelectOptions.map((opt) => {
                        const checked = defaultMultiIds.includes(opt.id)
                        return (
                          <label
                            key={opt.id}
                            className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-[var(--db-border)] bg-[var(--db-surface)] px-2.5 py-1 text-xs text-[var(--db-text)]"
                          >
                            <input
                              type="checkbox"
                              checked={checked}
                              onChange={(e) => {
                                if (e.target.checked) {
                                  setDefaultMultiIds((prev) => [...prev, opt.id])
                                } else {
                                  setDefaultMultiIds((prev) => prev.filter((id) => id !== opt.id))
                                }
                              }}
                              className="h-3.5 w-3.5 rounded accent-[var(--db-accent)]"
                            />
                            <span>{opt.name}</span>
                          </label>
                        )
                      })}
                    </div>
                  ) : (
                    <p className="text-[11px] text-[var(--db-text-muted)]">
                      {copy.savedOptionsHint}
                    </p>
                  )}
                </fieldset>
              ) : (
                <div>
                  <label htmlFor={defaultValueId} className="mb-1 block text-xs font-medium">
                    {copy.defaultValue}
                  </label>

                  {selectedType === 'checkbox' ? (
                    <select
                      id={defaultValueId}
                      value={defaultInput}
                      onChange={(e) => setDefaultInput(e.target.value)}
                      className={inputClassName}
                    >
                      <option value="">{copy.noneOption}</option>
                      <option value="true">{copy.trueOption}</option>
                      <option value="false">{copy.falseOption}</option>
                    </select>
                  ) : selectedType === 'rating' ? (
                    <select
                      id={defaultValueId}
                      value={defaultInput}
                      onChange={(e) => setDefaultInput(e.target.value)}
                      className={inputClassName}
                    >
                      <option value="">{copy.noneOption}</option>
                      {Array.from({ length: ratingMax }, (_, idx) => String(idx + 1)).map(
                        (step) => (
                          <option key={step} value={step}>
                            {step}
                          </option>
                        ),
                      )}
                    </select>
                  ) : selectedType === 'singleSelect' ? (
                    <div className="space-y-1">
                      <select
                        id={defaultValueId}
                        value={defaultInput}
                        onChange={(e) => setDefaultInput(e.target.value)}
                        className={inputClassName}
                      >
                        <option value="">{copy.noneOption}</option>
                        {savedSelectOptions.map((opt) => (
                          <option key={opt.id} value={opt.id}>
                            {opt.name}
                          </option>
                        ))}
                      </select>
                      {selectOptions.length > 0 && savedSelectOptions.length === 0 ? (
                        <p className="text-[11px] text-[var(--db-text-muted)]">
                          {copy.savedOptionsHint}
                        </p>
                      ) : null}
                    </div>
                  ) : selectedType === 'collaborator' ? (
                    <select
                      id={defaultValueId}
                      value={defaultInput}
                      onChange={(e) => setDefaultInput(e.target.value)}
                      className={inputClassName}
                    >
                      <option value="">{copy.noneOption}</option>
                      {users.map((u) => (
                        <option key={u.id} value={u.id}>
                          {u.name}
                        </option>
                      ))}
                      {defaultInput && !users.some((u) => u.id === defaultInput) ? (
                        <option value={defaultInput}>{defaultInput}</option>
                      ) : null}
                    </select>
                  ) : selectedType === 'date' ? (
                    <input
                      id={defaultValueId}
                      type="date"
                      value={defaultInput}
                      onChange={(e) => setDefaultInput(e.target.value)}
                      className={inputClassName}
                    />
                  ) : selectedType === 'dateTime' ? (
                    <input
                      id={defaultValueId}
                      type="datetime-local"
                      value={defaultInput}
                      onChange={(e) => setDefaultInput(e.target.value)}
                      className={inputClassName}
                    />
                  ) : selectedType === 'number' ? (
                    <input
                      id={defaultValueId}
                      type="text"
                      inputMode="decimal"
                      value={defaultInput}
                      onChange={(e) => {
                        setLocalError(null)
                        setDefaultInput(e.target.value)
                      }}
                      className={inputClassName}
                    />
                  ) : (
                    <input
                      id={defaultValueId}
                      type={
                        selectedType === 'email'
                          ? 'email'
                          : selectedType === 'url'
                            ? 'url'
                            : selectedType === 'phone'
                              ? 'tel'
                              : 'text'
                      }
                      value={defaultInput}
                      onChange={(e) => setDefaultInput(e.target.value)}
                      className={inputClassName}
                    />
                  )}
                </div>
              )}
            </section>
          ) : null}
        </div>

        {dependencyPreview?.error ? (
          <p role="alert" className="text-sm text-[var(--db-danger)]">
            {describeError(dependencyPreview.error)}
          </p>
        ) : waitingForImpact ? (
          <p role="status" className="text-sm text-[var(--db-text-muted)]">
            {t.loading}
          </p>
        ) : (
          <DependencyImpact impact={dependencyPreview?.data} />
        )}

        <div className="flex justify-end gap-2 border-t border-[var(--db-border-subtle)] pt-3">
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg border border-[var(--db-border)] px-3.5 py-2 text-sm font-medium transition-colors hover:bg-[var(--db-surface-hover)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            {t.cancel}
          </button>
          <button
            type="submit"
            disabled={pending || merging || waitingForImpact || Boolean(dependencyPreview?.error)}
            className="rounded-lg bg-[var(--db-accent)] px-4 py-2 text-sm font-medium text-[var(--db-accent-text)] transition hover:bg-[var(--db-accent-hover)] disabled:opacity-60 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--db-accent)]"
          >
            {pending ? t.saving : mode === 'edit' ? t.save : t.create}
          </button>
        </div>
      </form>
    </Modal>
  )
}
