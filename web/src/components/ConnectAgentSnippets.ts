// The snippets of the "Connect an AI agent" dialog: one template per client.
//
// Formats checked on 2026-12-06 against the vendors' own pages (the date to
// check again from is in the commit history):
//  - Claude Code: `claude mcp add --transport http <name> <url> --header "..."`
//    (code.claude.com/docs/en/mcp)
//  - Claude Desktop: claude_desktop_config.json with `mcpServers` and a local
//    command (modelcontextprotocol.io/docs/develop/connect-local-servers). The
//    command is DeskDB's local bridge `deskdb mcp`, which reads DESKDB_URL and
//    DESKDB_TOKEN.
//  - VS Code: mcp.json with `servers`, `type: "http"`, `headers` and a
//    password `inputs` entry, so that the token is asked for and not stored in
//    the file (code.visualstudio.com/docs/agents/reference/mcp-configuration)
//  - Cursor: mcp.json with `mcpServers`, `url` and `headers`. Cursor's own
//    page redirected to another site on the check day, so the format was taken
//    from LM Studio, which documents the same shape.
//  - Gemini CLI: `gemini mcp add --transport http --header "..." <name> <url>`
//    (the CLI's docs/tools/mcp-server.md)
//  - Open WebUI: Admin settings, Integrations, External Tool Servers, type
//    "MCP (Streamable HTTP)", Auth "Bearer" (docs.openwebui.com, needs v0.6.31)
//  - LM Studio: mcp.json with `mcpServers`, `url` and `headers`
//    (lmstudio.ai/docs/app/mcp)
//  - n8n: the MCP Client Tool node. Its page names only an "SSE Endpoint"
//    field and Bearer authentication; DeskDB speaks Streamable HTTP only, so
//    the snippet says to pick the HTTP Streamable transport where the node
//    offers it.

import type { Messages } from '../lib/i18n'

export type ClientId =
  | 'claude-code'
  | 'claude-desktop'
  | 'vscode'
  | 'cursor'
  | 'gemini'
  | 'open-webui'
  | 'lm-studio'
  | 'n8n'
  | 'other'

/** How the text of a snippet is meant to be used. */
export type SnippetKind = 'command' | 'json' | 'fields'

export interface Snippet {
  kind: SnippetKind
  /** What to copy. For `fields`, one `Label: value` per line. */
  text: string
}

export const CLIENTS: readonly { id: ClientId; label: string }[] = [
  { id: 'claude-code', label: 'Claude Code' },
  { id: 'claude-desktop', label: 'Claude Desktop' },
  { id: 'vscode', label: 'VS Code' },
  { id: 'cursor', label: 'Cursor' },
  { id: 'gemini', label: 'Gemini CLI' },
  { id: 'open-webui', label: 'Open WebUI' },
  { id: 'lm-studio', label: 'LM Studio' },
  { id: 'n8n', label: 'n8n' },
  { id: 'other', label: '' }, // named by the dialog, in the person's language
]

/** The name every client file uses for the server. */
export const SERVER_NAME = 'deskdb'

/** The address of the endpoint for an origin such as https://db.example.org. */
export function endpointOf(origin: string): string {
  return `${origin.replace(/\/+$/, '')}/mcp`
}

/** Quotes a value for a POSIX shell. */
export function shellQuote(value: string): string {
  return `'${value.replace(/'/g, `'\\''`)}'`
}

const json = (value: unknown) => JSON.stringify(value, null, 2)

/** The snippet of one client. `origin` has no path; `token` is the secret shown once. */
export function snippetFor(client: ClientId, origin: string, token: string): Snippet {
  const url = endpointOf(origin)
  const header = `Authorization: Bearer ${token}`
  switch (client) {
    case 'claude-code':
      return {
        kind: 'command',
        text: `claude mcp add --transport http ${SERVER_NAME} ${shellQuote(url)} --header ${shellQuote(header)}`,
      }
    case 'claude-desktop':
      return {
        kind: 'json',
        text: json({
          mcpServers: {
            [SERVER_NAME]: {
              command: 'deskdb',
              args: ['mcp'],
              env: { DESKDB_URL: origin.replace(/\/+$/, ''), DESKDB_TOKEN: token },
            },
          },
        }),
      }
    case 'vscode':
      return {
        kind: 'json',
        text: json({
          inputs: [
            {
              type: 'promptString',
              id: 'deskdb-token',
              description: 'DeskDB API token',
              password: true,
            },
          ],
          servers: {
            [SERVER_NAME]: {
              type: 'http',
              url,
              // biome-ignore lint/suspicious/noTemplateCurlyInString: VS Code's own input syntax
              headers: { Authorization: 'Bearer ${input:deskdb-token}' },
            },
          },
        }),
      }
    case 'cursor':
    case 'lm-studio':
      return {
        kind: 'json',
        text: json({
          mcpServers: { [SERVER_NAME]: { url, headers: { Authorization: `Bearer ${token}` } } },
        }),
      }
    case 'gemini':
      return {
        kind: 'command',
        text: `gemini mcp add --transport http --header ${shellQuote(header)} ${SERVER_NAME} ${shellQuote(url)}`,
      }
    case 'open-webui':
      return {
        kind: 'fields',
        text: ['Type: MCP (Streamable HTTP)', `URL: ${url}`, 'Auth: Bearer', `Key: ${token}`].join(
          '\n',
        ),
      }
    case 'n8n':
      return {
        kind: 'fields',
        text: [
          `Endpoint: ${url}`,
          'Server Transport: HTTP Streamable',
          'Authentication: Bearer Auth',
          `Token: ${token}`,
        ].join('\n'),
      }
    case 'other':
      return {
        kind: 'fields',
        text: [`Address: ${url}`, 'Transport: Streamable HTTP', `Header: ${header}`].join('\n'),
      }
  }
}

/** Where a client's snippet goes, as a key of the i18n catalogue. */
export const SNIPPET_WHERE: Record<ClientId, keyof Messages> = {
  'claude-code': 'connectAgentWhereClaudeCode',
  'claude-desktop': 'connectAgentWhereClaudeDesktop',
  vscode: 'connectAgentWhereVscode',
  cursor: 'connectAgentWhereCursor',
  gemini: 'connectAgentWhereGemini',
  'open-webui': 'connectAgentWhereOpenWebui',
  'lm-studio': 'connectAgentWhereLmStudio',
  n8n: 'connectAgentWhereN8n',
  other: 'connectAgentWhereOther',
}
