export const startupMessageKeys: readonly string[]
export function readLocaleRegistry(directory?: URL, defaultLocale?: string): {
  defaultLocale: string
  resources: readonly {
    id: string
    startup: URL
    catalogs: readonly { name: string; url: URL }[]
  }[]
}
