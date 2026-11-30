import { defineConfig } from '@hey-api/openapi-ts'

// The generator reads the OpenAPI document the Go server writes and makes the
// TypeScript types and client the web app is built on. Run it with `make gen-api`.
//
// It runs with TypeScript 6 on purpose: it uses the JavaScript compiler API,
// which TypeScript 7, a native compiler, no longer ships. The web app itself
// is type-checked with TypeScript 7.
//
// The input path has to start with "./". Without it, the generator takes any
// path of exactly two segments for the name of a project in its cloud registry.
export default defineConfig({
  input: './api/openapi.json',
  output: 'web/src/lib/api/generated',
  plugins: ['@hey-api/typescript', '@hey-api/sdk'],
})
