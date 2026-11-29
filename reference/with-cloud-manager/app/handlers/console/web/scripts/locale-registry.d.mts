export type LocaleResource = {
  id: string
  direction: 'ltr' | 'rtl'
  startup: URL
  catalogs: readonly { name: string; url: URL }[]
}

export function readLocaleResource(id: string, directory: URL): LocaleResource

export function readLocaleRegistry(directory?: URL, defaultLocale?: string): {
  defaultLocale: string
  resources: readonly LocaleResource[]
}
