import type { Messages } from '../../lib/i18n'

export type FieldTypeId =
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

export type CategoryKey = 'text' | 'numbers' | 'selection' | 'dates' | 'people' | 'files' | 'links'

export interface FieldTypeMeta {
  type: FieldTypeId
  category: CategoryKey
  keywords: string
}

export const FIELD_CATEGORIES: readonly CategoryKey[] = [
  'text',
  'numbers',
  'selection',
  'dates',
  'people',
  'files',
  'links',
]

export function categoryLabel(key: CategoryKey, t: Messages): string {
  return {
    text: t.fieldCategoryText,
    numbers: t.fieldCategoryNumbers,
    selection: t.fieldCategorySelection,
    dates: t.fieldCategoryDates,
    people: t.fieldCategoryPeople,
    files: t.fieldCategoryFiles,
    links: t.fieldCategoryLinks,
  }[key]
}

export const FIELD_TYPE_CATALOG: readonly FieldTypeMeta[] = [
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

export function fieldTypeLabel(type: string, t: Messages): string {
  const labels: Record<string, string> = {
    lookup: t.fieldTypeLookup,
    rollup: t.fieldTypeRollup,
    text: t.fieldTypeText,
    longText: t.fieldTypeLongText,
    number: t.fieldTypeNumber,
    rating: t.fieldTypeRating,
    checkbox: t.fieldTypeCheckbox,
    singleSelect: t.fieldTypeSingleSelect,
    multiSelect: t.fieldTypeMultiSelect,
    date: t.fieldTypeDate,
    dateTime: t.fieldTypeDateTime,
    email: t.fieldTypeEmail,
    url: t.fieldTypeUrl,
    phone: t.fieldTypePhone,
    collaborator: t.fieldTypeCollaborator,
    attachment: t.fieldTypeAttachment,
    autoNumber: t.fieldTypeAutoNumber,
    formula: t.fieldTypeFormula,
    reference: t.fieldTypeReference,
    createdTime: t.fieldTypeCreatedTime,
    lastModifiedTime: t.fieldTypeLastModifiedTime,
    createdBy: t.fieldTypeCreatedBy,
    lastModifiedBy: t.fieldTypeLastModifiedBy,
    link: t.fieldTypeLink,
  }
  return labels[type] ?? type
}
