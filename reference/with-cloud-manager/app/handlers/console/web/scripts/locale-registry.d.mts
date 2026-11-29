export type LocaleResource = {
  id: string
  startup: URL
  catalogs: readonly { name: string; url: URL }[]
}

export function readLocaleRegistry(directory?: URL, defaultLocale?: string): {
  defaultLocale: string
  resources: readonly LocaleResource[]
}
