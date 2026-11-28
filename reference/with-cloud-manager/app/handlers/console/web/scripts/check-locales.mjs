import { readdir, readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { consoleMessages } from './locale-source.mjs'

const root = 'src/shared/i18n'
const readJSON = async (path) => JSON.parse(await readFile(path, 'utf8'))
const startup = new Map(['console.title', 'console.loadError', 'console.language', 'console.languageName',
  'console.javascriptRequired'].map((key) => [key, 0]))

async function collect() {
  const files = await readdir('src', { withFileTypes: true, recursive: true })
  const modules = files.filter((file) => file.isFile() && /\.tsx?$/.test(file.name) && !file.name.endsWith('.d.ts') &&
    file.parentPath !== root)
  const messages = new Map()
  const analyses = await Promise.all(modules.map(async (file) => {
    const path = join(file.parentPath, file.name)
    return consoleMessages(await readFile(path, 'utf8'), path)
  }))
  const errors = analyses.flatMap((analysis) => analysis.errors)
  if (errors.length) throw new Error(errors.join('\n'))
  for (const analysis of analyses) {
    for (const [key, arity] of analysis.messages) {
      if (startup.has(key)) continue
      if (messages.has(key) && messages.get(key) !== arity) throw new Error(`${key} 的插值数量不一致`)
      messages.set(key, arity)
    }
  }
  return messages
}

function checkCatalog(locale, entries, expected) {
  for (const [key, arity] of expected) {
    const text = entries[key]
    if (typeof text !== 'string' || !text.trim()) throw new Error(`${locale} 缺少翻译 ${key}`)
    const placeholders = new Set([...text.matchAll(/\{\{(\d+)}}/g)].map((match) => Number(match[1])))
    if (placeholders.size !== arity || [...placeholders].some((position) => position >= arity)) {
      throw new Error(`${locale} 的插值与调用不匹配 ${key}`)
    }
  }
  if (Object.keys(entries).length !== expected.size) throw new Error(`${locale} 的词条与源码不一致`)
}

const messages = await collect()
if (process.argv[2] === '--list') {
  console.log(JSON.stringify(Object.fromEntries([...messages].sort()), null, 2))
} else {
  const config = await readJSON(join(root, 'locales.json'))
  const locales = Intl.getCanonicalLocales(config.supportedLocales)
  if (locales.join() !== config.supportedLocales.join() || !locales.includes(config.defaultLocale)) {
    throw new Error('语言清单须使用唯一、规范的 BCP 47 标签，并包含默认语言')
  }
  for (const locale of locales) {
    const directory = join(root, 'messages', locale)
    checkCatalog(locale, await readJSON(join(directory, 'startup.json')), startup)
    checkCatalog(locale, await readJSON(join(directory, 'console.json')), messages)
  }
  console.log(`已核对 ${locales.length} 种语言的 ${startup.size + messages.size} 条控制台文案`)
}
