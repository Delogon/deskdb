import { defineCollection } from 'astro:content'
import { docsLoader } from '@astrojs/starlight/loaders'
import { docsSchema } from '@astrojs/starlight/schema'
import { z } from 'astro/zod'

export const collections = {
  docs: defineCollection({
    loader: docsLoader(),
    schema: docsSchema({
      // The path of the page in docs/, set by scripts/sync-docs.mjs.
      extend: z.object({ sourcePath: z.string().optional() }),
    }),
  }),
}
