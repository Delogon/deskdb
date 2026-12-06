import { describe, expect, it } from 'vitest'
import { CLIENTS, endpointOf, shellQuote, snippetFor } from './ConnectAgentSnippets'

const ORIGIN = 'https://db.example.org/'
const TOKEN = 'dsk_Ab-_9xYz'

/** Splits a command line the way a POSIX shell does, for quotes only. */
function words(line: string): string[] {
  const out: string[] = []
  let cur = ''
  let quote: string | null = null
  let started = false
  for (let i = 0; i < line.length; i++) {
    const c = line[i] as string
    if (quote) {
      if (c === quote) quote = null
      else cur += c
    } else if (c === "'" || c === '"') {
      quote = c
      started = true
    } else if (c === '\\' && i + 1 < line.length) {
      cur += line[++i]
    } else if (c === ' ') {
      if (cur || started) out.push(cur)
      cur = ''
      started = false
    } else cur += c
  }
  if (quote) throw new Error('unterminated quote')
  if (cur || started) out.push(cur)
  return out
}

describe('snippets', () => {
  it('has one for every client, and the token and address appear where the client needs them', () => {
    expect(CLIENTS).toHaveLength(9)
    for (const { id } of CLIENTS) {
      const s = snippetFor(id, ORIGIN, TOKEN)
      expect(s.text.length).toBeGreaterThan(0)
      // The VS Code file asks for the token instead of storing it.
      if (id === 'vscode') expect(s.text).not.toContain(TOKEN)
      else expect(s.text).toContain(TOKEN)
      if (id !== 'claude-desktop') expect(s.text).toContain('https://db.example.org/mcp')
    }
  })

  it('stays valid JSON where it is JSON', () => {
    for (const { id } of CLIENTS) {
      const s = snippetFor(id, ORIGIN, TOKEN)
      if (s.kind !== 'json') continue
      expect(() => JSON.parse(s.text)).not.toThrow()
    }
    const desktop = JSON.parse(snippetFor('claude-desktop', ORIGIN, TOKEN).text)
    expect(desktop.mcpServers.deskdb).toEqual({
      command: 'deskdb',
      args: ['mcp'],
      env: { DESKDB_URL: 'https://db.example.org', DESKDB_TOKEN: TOKEN },
    })
    const vscode = JSON.parse(snippetFor('vscode', ORIGIN, TOKEN).text)
    expect(vscode.servers.deskdb.type).toBe('http')
    // biome-ignore lint/suspicious/noTemplateCurlyInString: VS Code's own input syntax
    expect(vscode.servers.deskdb.headers.Authorization).toBe('Bearer ${input:deskdb-token}')
    expect(vscode.inputs[0]).toMatchObject({ id: 'deskdb-token', password: true })
    for (const id of ['cursor', 'lm-studio'] as const) {
      const cfg = JSON.parse(snippetFor(id, ORIGIN, TOKEN).text)
      expect(cfg.mcpServers.deskdb.url).toBe('https://db.example.org/mcp')
      expect(cfg.mcpServers.deskdb.headers.Authorization).toBe(`Bearer ${TOKEN}`)
    }
  })

  it('stays a valid command where it is a command', () => {
    const code = words(snippetFor('claude-code', ORIGIN, TOKEN).text)
    expect(code).toEqual([
      'claude',
      'mcp',
      'add',
      '--transport',
      'http',
      'deskdb',
      'https://db.example.org/mcp',
      '--header',
      `Authorization: Bearer ${TOKEN}`,
    ])
    const gemini = words(snippetFor('gemini', ORIGIN, TOKEN).text)
    expect(gemini).toEqual([
      'gemini',
      'mcp',
      'add',
      '--transport',
      'http',
      '--header',
      `Authorization: Bearer ${TOKEN}`,
      'deskdb',
      'https://db.example.org/mcp',
    ])
  })

  it('lists fields as Label: value lines', () => {
    for (const id of ['open-webui', 'n8n', 'other'] as const) {
      const s = snippetFor(id, ORIGIN, TOKEN)
      expect(s.kind).toBe('fields')
      for (const line of s.text.split('\n')) expect(line).toMatch(/^[A-Za-z ]+: \S/)
    }
  })

  it('quotes what a shell would split', () => {
    expect(words(shellQuote("a b'c"))).toEqual(["a b'c"])
    expect(endpointOf('http://localhost:8080//')).toBe('http://localhost:8080/mcp')
  })
})
