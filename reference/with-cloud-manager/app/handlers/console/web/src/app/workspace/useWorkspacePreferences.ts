import { translate } from '../../shared/i18n/runtime'
import { useLayoutEffect, useState } from 'react'

export const themeOptions = [
  ['system', translate('ui.following_system')],
  ['light', translate('ui.light')],
  ['dark', translate('ui.dark')],
] as const

export type Theme = typeof themeOptions[number][0]

function readPreference(key: string) {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

function writePreference(key: string, value: string) {
  try {
    localStorage.setItem(key, value)
  } catch {
    // Keep the current page switchable even when storage is unavailable.
  }
}

export function useWorkspacePreferences() {
  const [theme, setTheme] = useState<Theme>(() => {
    const stored = readPreference('cloud-manager-theme')
    return stored === 'light' || stored === 'dark' ? stored : 'system'
  })
  const [collapsed, setCollapsed] = useState(() => readPreference('cloud-manager-rail') === 'collapsed')

  useLayoutEffect(() => {
    if (theme === 'system') delete document.documentElement.dataset.theme
    else document.documentElement.dataset.theme = theme
  }, [theme])

  return {
    theme, collapsed,
    selectTheme(value: Theme) {
      setTheme(value)
      writePreference('cloud-manager-theme', value)
    },
    toggleRail() {
      setCollapsed(!collapsed)
      writePreference('cloud-manager-rail', collapsed ? 'expanded' : 'collapsed')
    },
  }
}
