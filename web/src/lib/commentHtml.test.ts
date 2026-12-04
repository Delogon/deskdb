import { describe, expect, it } from 'vitest'
import { mentionQueryAt } from '../components/CommentEditor'
import { sanitizeComment } from './commentHtml'
import { validateViewSearch } from './viewLocation'

const id = '01930000-0000-7000-8000-000000000001'

describe('sanitizeComment', () => {
  it('keeps formatting and mentions', async () => {
    const html = `<p>Hi <strong>you</strong> <span data-type="mention" data-id="${id}">@Grace</span></p><ul><li>one</li></ul>`
    expect(await sanitizeComment(html)).toBe(html)
  })

  it('drops scripts, handlers and dangerous links', async () => {
    const out = await sanitizeComment(
      '<p onclick="steal()">a<script>steal()</script><img src=x onerror="steal()">' +
        '<a href="javascript:steal()">x</a><a href="https://example.org">ok</a>' +
        '<iframe src="https://evil.example"></iframe><span data-type="other" data-id="x" data-foo="1" style="color:red">s</span></p>',
    )
    for (const banned of [
      'onclick',
      'script',
      '<img',
      'onerror',
      'javascript:',
      'iframe',
      'style',
      'data-type',
      'data-foo',
    ]) {
      expect(out).not.toContain(banned)
    }
    expect(out).toContain(
      '<a href="https://example.org" target="_blank" rel="noopener noreferrer nofollow">ok</a>',
    )
  })

  it('drops a mention without a valid id', async () => {
    const out = await sanitizeComment('<span data-type="mention" data-id="nope">@x</span>')
    expect(out).toBe('<span>@x</span>')
  })
})

describe('mentionQueryAt', () => {
  it('finds an @ being typed', () => {
    expect(mentionQueryAt('Hello @gr', 20)).toEqual({ query: 'gr', from: 17, to: 20 })
    expect(mentionQueryAt('@', 1)).toEqual({ query: '', from: 0, to: 1 })
    expect(mentionQueryAt('mail me@example', 15)).toBeNull()
    expect(mentionQueryAt('@ada and more', 13)).toBeNull()
  })
})

describe('validateViewSearch', () => {
  it('keeps a comment only with its record', () => {
    expect(validateViewSearch({ record: id, comment: id.toUpperCase() })).toMatchObject({
      record: id,
      comment: id,
    })
    expect(validateViewSearch({ comment: id }).comment).toBeUndefined()
    expect(validateViewSearch({ record: id, comment: 'x' }).comment).toBeUndefined()
  })
})
