import assert from 'node:assert/strict'
import { test } from 'node:test'
import { check, evaluate, SHIPPED } from './check-web-licenses.mjs'

test('an expression is satisfied by one side of OR and both sides of AND', () => {
  assert.equal(evaluate('MIT', SHIPPED), true)
  assert.equal(evaluate('(MPL-2.0 OR Apache-2.0)', SHIPPED), true)
  assert.equal(evaluate('MPL-2.0', SHIPPED), false)
  assert.equal(evaluate('MIT AND GPL-3.0-only', SHIPPED), false)
  assert.equal(evaluate('MIT AND (ISC OR GPL-3.0-only)', SHIPPED), true)
  assert.equal(evaluate('GPL-3.0-or-later', SHIPPED), false)
  assert.equal(evaluate('UNKNOWN', SHIPPED), false)
  assert.equal(evaluate('', SHIPPED), false)
})

test('a shipped package outside the list fails, a development one has more room', () => {
  const doc = { 'MPL-2.0': [{ name: 'tool' }] }
  assert.equal(check(doc, {}, []).length, 1)
  assert.equal(check({}, doc, []).length, 0)
  assert.equal(check({}, { 'AGPL-3.0-only': [{ name: 'bad' }] }, []).length, 1)
})

test('an exception admits its package and goes stale when not needed', () => {
  const exception = {
    name: 'tool',
    license: 'MPL-2.0',
    reason: 'build time',
    reviewed: '2026-12-04',
  }
  assert.deepEqual(check({ 'MPL-2.0': [{ name: 'tool' }] }, {}, [exception]), [])
  assert.equal(check({}, {}, [exception]).length, 1)
  // The licence changed since the review: the exception no longer applies.
  assert.equal(check({ 'GPL-3.0-only': [{ name: 'tool' }] }, {}, [exception]).length, 2)
  assert.equal(
    check({ 'MPL-2.0': [{ name: 'tool' }] }, {}, [{ ...exception, reviewed: '' }]).length,
    1,
  )
})
