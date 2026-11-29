declare module 'virtual:console-locales' {
  type Catalog = Readonly<Record<string, string>>
  export const defaultLocale: string
  export const locales: readonly {
    readonly id: string
    readonly direction: 'ltr' | 'rtl'
    readonly startup: Catalog
    readonly load: () => Promise<Catalog>
  }[]
}
