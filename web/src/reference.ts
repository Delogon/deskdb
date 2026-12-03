// The interactive API reference, a page of its own next to the app. Scalar
// (MIT) renders the OpenAPI document the server publishes; a reader tries an
// endpoint with a personal access token from Settings → API tokens.
//
// Nothing here talks to anyone but this server: Scalar's telemetry, AI agent,
// MCP and hosted fonts are off, and the page's Content-Security-Policy allows
// connections to its own origin only.
import { createApiReference } from '@scalar/api-reference'
import '@scalar/api-reference/style.css'

createApiReference('#reference', {
  url: '/api/openapi.json',
  title: 'DeskDB API',
  telemetry: false,
  withDefaultFonts: false,
  showDeveloperTools: 'never',
  hideClientButton: false,
  persistAuth: false,
  documentDownloadType: 'json',
  agent: { disabled: true },
  mcp: { disabled: true },
  authentication: { preferredSecurityScheme: 'token' },
})
