import assert from 'node:assert/strict'
import { test } from 'node:test'
import { findLiterals } from './check-i18n-literals.mjs'

const texts = (source, name = 'x.tsx') => findLiterals(name, source).map((f) => f.text)

test('finds text between tags, in attributes and as string expressions', () => {
  const source = `
    export const A = () => (
      <div title="Tooltip text" aria-label={'Label text'}>
        Plain text
        <b>{'Bold text'}</b>
        <input placeholder="Type here" />
      </div>
    )`
  assert.deepEqual(texts(source), [
    'Tooltip text',
    'Label text',
    'Plain text',
    'Bold text',
    'Type here',
  ])
})

test('finds text in label and title properties and parameter defaults', () => {
  const source = `
    const items = [{ label: 'Hide in view' }]
    function B({ ariaLabel = 'Editor' }) { return ariaLabel }`
  assert.deepEqual(texts(source), ['Hide in view', 'Editor'])
})

test('ignores catalogue lookups, keys, symbols, numbers and attribute values that are not text', () => {
  const source = `
    export const A = ({ t }) => (
      <div className="flex gap-2" data-kind="card" title={t.title}>
        {t.heading}
        <span>·</span>
        <span>12</span>
        {'viewGrid'}
      </div>
    )`
  assert.deepEqual(texts(source), [])
})

test('reads generics in .ts files as types, not as JSX', () => {
  assert.deepEqual(
    texts('function run<T>(task: () => Promise<T>): Promise<T> { return task() }', 'x.ts'),
    [],
  )
})
