import './lib/api/client'
import './styles/app.css'

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider } from '@tanstack/react-router'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { ToastProvider } from './components/Toast'
import { A11yProvider } from './lib/a11y'
import { whenSessionEnds } from './lib/api/errors'
import { keys } from './lib/api/queries'
import { I18nProvider, preloadLocale } from './lib/i18n'
import { ThemeProvider } from './lib/theme'
import { router } from './router'

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      refetchOnWindowFocus: false,
    },
  },
})

whenSessionEnds(() => {
  queryClient.setQueryData(keys.session, null)
})

const rootElement = document.getElementById('root')
if (rootElement) {
  // The catalogue of the starting language is fetched first, so the first
  // paint is already in it.
  await preloadLocale().catch(() => undefined)
  createRoot(rootElement).render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <ThemeProvider>
          <A11yProvider>
            <I18nProvider>
              <ToastProvider>
                <RouterProvider router={router} />
              </ToastProvider>
            </I18nProvider>
          </A11yProvider>
        </ThemeProvider>
      </QueryClientProvider>
    </StrictMode>,
  )
}
