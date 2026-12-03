import { describe, expect, it } from 'vitest'
import type { Template } from './api/generated'
import { parseTemplate, templateCounts } from './templates'

const doc: Template = {
  version: 1,
  name: 'Projects',
  includesRecords: true,
  tables: [
    {
      id: 't1',
      name: 'Projects',
      fields: [{ id: 'f1', name: 'Name', type: 'text' }],
      views: [{ id: 'v1', name: 'Grid', kind: 'grid' }],
      records: [{ id: 'r1', values: { f1: 'Apollo' } }],
    },
    { id: 't2', name: 'Tasks', fields: [{ id: 'f2', name: 'Name', type: 'text' }], views: [] },
  ],
}

describe('parseTemplate', () => {
  it('reads a template document', () => {
    expect(parseTemplate(JSON.stringify(doc))).toEqual(doc)
  })

  it('refuses what is not a template of this version', () => {
    expect(parseTemplate('not json')).toBeUndefined()
    expect(parseTemplate('[1, 2]')).toBeUndefined()
    expect(parseTemplate('{}')).toBeUndefined()
    expect(parseTemplate(JSON.stringify({ ...doc, version: 2 }))).toBeUndefined()
    expect(parseTemplate(JSON.stringify({ ...doc, tables: [] }))).toBeUndefined()
    expect(parseTemplate(JSON.stringify({ ...doc, tables: [null] }))).toBeUndefined()
  })
})

describe('templateCounts', () => {
  it('counts the tables and views and says whether there are records', () => {
    expect(templateCounts(doc)).toEqual({ tables: 2, views: 1, records: true })
    expect(templateCounts({ version: 1, includesRecords: false, tables: null })).toEqual({
      tables: 0,
      views: 0,
      records: false,
    })
  })
})
