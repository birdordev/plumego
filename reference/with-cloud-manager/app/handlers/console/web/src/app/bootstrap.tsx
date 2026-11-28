import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { loadConsoleLocale, translate } from '../shared/i18n/runtime'

export async function bootstrap() {
  const root = document.getElementById('root')
  if (!root) return
  try {
    await loadConsoleLocale()
    const { App } = await import('./App')
    createRoot(root).render(<StrictMode><App /></StrictMode>)
  } catch {
    const error = document.createElement('p')
    error.setAttribute('role', 'alert')
    error.textContent = translate('console.loadError')
    root.replaceChildren(error)
  }
}
