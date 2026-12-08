import { defineRouteMiddleware } from '@astrojs/starlight/route-data'

// Tells agents that every page has a Markdown copy (see pages/[...slug].md.ts).
export const onRequest = defineRouteMiddleware((context) => {
  const route = context.locals.starlightRoute
  // Pages that do not come from docs/ (the 404 page) have no Markdown copy.
  if (!route.entry.data.sourcePath) return
  const base = import.meta.env.BASE_URL.replace(/\/$/, '')
  route.head.push({
    tag: 'link',
    attrs: {
      rel: 'alternate',
      type: 'text/markdown',
      href: `${base}/${route.entry.id || 'index'}.md`,
    },
  })
})
