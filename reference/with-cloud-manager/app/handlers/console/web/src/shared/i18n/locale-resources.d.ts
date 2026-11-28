declare module 'virtual:console-locales' {
  type Catalog = Readonly<Record<string, string>>
  export const bootResources: Readonly<Record<string, Catalog>>
  export const catalogLoaders: Readonly<Record<string, () => Promise<Catalog>>>
}
