import { satteri } from '@astrojs/markdown-satteri'
import starlight from '@astrojs/starlight'
import { defineConfig, passthroughImageService } from 'astro/config'
import starlightLlmsTxt from 'starlight-llms-txt'
import docsLinks from './src/remark-docs-links.mjs'

export default defineConfig({
  site: 'https://delogon.github.io',
  base: '/deskdb',
  // The images are SVG or already sized: sharp (a native build) is not needed.
  image: { service: passthroughImageService() },
  markdown: { processor: satteri({ mdastPlugins: [docsLinks] }) },
  integrations: [
    starlight({
      title: 'DeskDB',
      description:
        'Documentation for DeskDB, an open-source database with a spreadsheet-style grid.',
      logo: {
        light: './src/assets/logo.svg',
        dark: './src/assets/logo-dark.svg',
        alt: 'DeskDB',
      },
      favicon: '/favicon.svg',
      social: [{ icon: 'github', label: 'GitHub', href: 'https://github.com/Delogon/deskdb' }],
      customCss: ['./src/styles/custom.css'],
      components: { PageTitle: './src/components/PageTitle.astro' },
      routeMiddleware: './src/routeData.ts',
      lastUpdated: false,
      plugins: [
        starlightLlmsTxt({
          projectName: 'DeskDB',
          description:
            'DeskDB is an open-source database with a spreadsheet-style grid, written in Go and React on top of PostgreSQL. It has a JSON API, an MCP server for AI agents and a read-only SQL interface.',
        }),
      ],
      sidebar: [
        {
          label: 'Start here',
          items: ['index', 'reference/install'],
        },
        { label: 'User guide', items: [{ autogenerate: { directory: 'guide' } }] },
        {
          label: 'AI agents',
          items: [
            { label: 'Connect a client', items: [{ autogenerate: { directory: 'agents' } }] },
            'reference/mcp',
            'reference/mcp-tools',
            'reference/oauth',
            'reference/sql',
            'reference/ai',
            'reference/cli',
          ],
        },
        {
          label: 'Running DeskDB',
          items: [
            { label: 'Admin guide', items: [{ autogenerate: { directory: 'admin' } }] },
            'reference/profiles',
            'reference/operations',
            'reference/postgres',
            'reference/admin',
            'reference/backup',
            'reference/pitr',
            'reference/snapshots',
            'reference/upgrading',
            'reference/security',
            'reference/threat-model',
            'reference/sso',
            'reference/two-factor',
            'reference/invitations',
            'reference/jobs',
            'reference/audit',
            'reference/permissions',
          ],
        },
        {
          label: 'Reference',
          items: [
            'api/getting-started',
            'reference/api',
            'reference/webhooks',
            'reference/automations',
            'reference/formulas',
            'reference/tables',
            'reference/pages',
            'reference/links',
            'reference/forms',
            'reference/templates',
            'reference/comments',
            'reference/notifications',
            'reference/accessibility',
            'reference/translating',
            'reference/scale',
            'reference/architecture',
            'reference/dependencies',
          ],
        },
        { label: 'Releases', items: [{ autogenerate: { directory: 'releases' } }] },
      ],
    }),
  ],
})
