import { readdir, readFile } from 'node:fs/promises'
import { join } from 'node:path'
import ts from 'typescript'
import { consoleMessages } from './locale-source.mjs'
import { validateLocales } from '../src/shared/i18n/match-locale.mjs'

const root = 'src/shared/i18n'
const readJSON = async (path) => JSON.parse(await readFile(path, 'utf8'))
const startup = new Map(['console.title', 'console.loadError', 'console.language', 'console.languageName',
  'console.javascriptRequired'].map((key) => [key, 0]))

async function collect() {
  const files = await readdir('src', { withFileTypes: true, recursive: true })
  const modules = files.filter((file) => file.isFile() && /\.tsx?$/.test(file.name) && !file.name.endsWith('.d.ts'))
  const messages = new Map()
  const analyses = await Promise.all(modules.map(async (file) => {
    const path = join(file.parentPath, file.name)
    return consoleMessages(await readFile(path, 'utf8'), path)
  }))
  const errors = analyses.flatMap((analysis) => analysis.errors)
  if (errors.length) throw new Error(errors.join('\n'))
  for (const analysis of analyses) {
    for (const [key, arity] of analysis.messages) {
      if (startup.has(key)) {
        if (arity !== startup.get(key)) throw new Error(key + ' 的启动文案插值数量不一致')
        continue
      }
      if (messages.has(key) && messages.get(key) !== arity) throw new Error(`${key} 的插值数量不一致`)
      messages.set(key, arity)
    }
  }
  return messages
}

async function readCatalog(path) {
  const source = await readFile(path, 'utf8')
  const entries = JSON.parse(source)
  const [statement] = ts.parseJsonText(path, source).statements
  if (!statement || !ts.isObjectLiteralExpression(statement.expression)) {
    throw new Error(path + ' 必须包含一个 JSON 对象')
  }
  if (statement.expression.properties.length !== Object.keys(entries).length) {
    throw new Error(path + ' 包含重复翻译键')
  }
  return entries
}

function checkCatalog(path, entries, expected) {
  for (const [key, arity] of expected) {
    const text = entries[key]
    if (typeof text !== 'string' || !text.trim()) throw new Error(path + ' 缺少翻译 ' + key)
    const placeholders = new Set([...text.matchAll(/\{\{(\d+)}}/g)].map((match) => Number(match[1])))
    if (placeholders.size !== arity || [...placeholders].some((position) => position >= arity)) {
      throw new Error(path + ' 的插值与调用不匹配 ' + key)
    }
  }
  for (const key of Object.keys(entries)) {
    if (!expected.has(key)) throw new Error(path + ' 包含未声明的翻译 ' + key)
  }
}

async function loadConsoleParts(locale) {
  const directory = join(root, 'messages', locale, 'console')
  const parts = new Map()
  for (const name of (await readdir(directory)).sort()) {
    if (!name.endsWith('.json')) continue
    const path = join(directory, name)
    if (!/^[a-z][a-z0-9-]*\.json$/.test(name)) throw new Error(path + ' 的业务词库文件名无效')
    parts.set(name, { path, entries: await readCatalog(path) })
  }
  return parts
}

function consoleLayout(parts, messages) {
  const layout = new Map()
  const assigned = new Set()
  for (const [name, { path, entries }] of parts) {
    const expected = new Map()
    for (const key of Object.keys(entries)) {
      if (!messages.has(key)) throw new Error(path + ' 包含未使用的翻译 ' + key)
      if (assigned.has(key)) throw new Error(path + ' 的翻译已在其他业务文件中定义 ' + key)
      assigned.add(key)
      expected.set(key, messages.get(key))
    }
    if (!expected.size) throw new Error(path + ' 没有词条')
    layout.set(name, expected)
  }
  for (const key of messages.keys()) {
    if (!assigned.has(key)) throw new Error('默认语言缺少翻译 ' + key)
  }
  return layout
}

function checkConsoleParts(locale, parts, layout) {
  for (const [name, expected] of layout) {
    const part = parts.get(name)
    if (!part) throw new Error(locale + ' 缺少业务词库 ' + name)
    checkCatalog(part.path, part.entries, expected)
  }
  for (const name of parts.keys()) {
    if (!layout.has(name)) throw new Error(locale + ' 包含未声明的业务词库 ' + name)
  }
}

async function checkLocaleDirectories(locales) {
  const directories = await readdir(join(root, 'messages'), { withFileTypes: true })
  const folders = new Set(directories.filter((entry) => entry.isDirectory()).map((entry) => entry.name))
  for (const locale of locales) {
    if (!folders.delete(locale)) throw new Error('缺少已登记语言的资源目录 ' + locale)
  }
  if (folders.size) throw new Error('存在未登记的语言资源目录 ' + [...folders].sort().join(', '))
}

const messages = await collect()
if (process.argv[2] === '--list') {
  console.log(JSON.stringify(Object.fromEntries([...messages].sort()), null, 2))
} else {
  const config = await readJSON(join(root, 'locales.json'))
  const locales = validateLocales(config.defaultLocale, config.supportedLocales)
  await checkLocaleDirectories(locales)
  const defaultParts = await loadConsoleParts(config.defaultLocale)
  const layout = consoleLayout(defaultParts, messages)
  for (const locale of locales) {
    const path = join(root, 'messages', locale, 'startup.json')
    checkCatalog(path, await readCatalog(path), startup)
    const parts = locale === config.defaultLocale ? defaultParts : await loadConsoleParts(locale)
    checkConsoleParts(locale, parts, layout)
  }
  console.log(`已核对 ${locales.length} 种语言的 ${startup.size + messages.size} 条控制台文案`)
}
