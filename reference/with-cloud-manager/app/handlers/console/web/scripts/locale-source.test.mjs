import assert from 'node:assert/strict'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { pathToFileURL } from 'node:url'
import { loadLocaleCatalogs, startupMessageKeys } from './locale-catalogs.mjs'
import { readLocaleRegistry } from './locale-registry.mjs'
import { consoleMessages } from './locale-source.mjs'
import { publishLocale, scaffoldLocale, syncLocale } from './locale-workflow.mjs'
import { resolveLocale, validateLocales } from '../src/shared/i18n/match-locale.mjs'
import { messageArity, renderMessage, renderMessageParts } from '../src/shared/i18n/message-template.mjs'

test('collects page message keys and interpolation arity', () => {
  const result = consoleMessages(`
    const button = <button aria-label={translate('ui.open')}>{translate('ui.open')}</button>
    const status = translate('ui.version', version, statusLabel)
    const details = <p>{translateRich('ui.details', <time>{date}</time>, statusLabel)}</p>
  `, 'feature.tsx')
  assert.deepEqual([...result.messages], [['ui.open', 0], ['ui.version', 2], ['ui.details', 2]])
  assert.deepEqual(result.errors, [])
})

test('rejects inline Chinese text and dynamic keys, keeps protocol keys', () => {
  const result = consoleMessages(`
    const payload = { '协议字段': true }
    const allowed = payload['协议字段']
    const header = <p aria-label="当前状态">详情</p>
    const title = translate(currentKey)
    const invalid = [translate('ui.open', count), translate('ui.open')]
  `, 'feature.tsx')
  assert.equal(result.errors.length, 4)
})

test('requires catalogs for visible JSX copy in any language', () => {
  const result = consoleMessages(`
    const example = '{"id":"item"}'
    const visible = <label>Project <input name="project" placeholder="Enter ID" /></label>
    const help = <p title={('Options')}>{'Beschreibung'}</p>
    const localized = <button type="button" aria-label={translate('ui.open')}>{translate('ui.open')}</button>
    const data = <input name="policy" placeholder={example} aria-describedby="policy-help" />
    const noText = <img alt="" src="/logo.svg" />
  `, 'feature.tsx')
  assert.equal(result.errors.length, 4)
  assert.deepEqual([...result.messages], [['ui.open', 0]])
})

test('requires catalogs for conditional and composed JSX copy', () => {
  const result = consoleMessages(`
    const button = <button title={state === 'busy' ? 'Bitte warten' : translate('ui.open')}
      aria-label={translate('ui.open') + ' ' + name}>{busy && 'Loading'}</button>
    const message = <p>{notice ?? \`Unknown project \${id}\`}</p>
    const link = <a aria-label={\`\${translate('ui.open')} \${name}\`}>{name}</a>
    const localized = <button title={busy ? translate('ui.loading') : translate('ui.open')}
      aria-label={translate('ui.open_item', name)}>{translate('ui.open')}</button>
    const option = <option value={busy ? 'busy' : 'ready'}>{formatState(state)}</option>
  `, 'feature.tsx')
  assert.equal(result.errors.filter((error) => error.includes('language resource file')).length, 3)
  assert.equal(result.errors.filter((error) => error.includes('with placeholders')).length, 2)
  assert.deepEqual([...result.messages], [['ui.open', 0], ['ui.loading', 0], ['ui.open_item', 1]])
})

test('requires catalogs for localized punctuation around translated text and values', () => {
  const result = consoleMessages(`
    const summary = <p>{translate('ui.summary')}{count}）</p>
    const receipt = translate('ui.receipt', receiptId) + '。'
    const help = <p>{translate('ui.title', count)} · {receiptId}</p>
    const data = record['项目（编号）']
  `, 'feature.tsx')
  assert.equal(result.errors.filter((error) => error.includes('language resource file')).length, 2)
  assert.equal(result.errors.filter((error) => error.includes('with placeholders')).length, 3)
  assert.deepEqual([...result.messages], [['ui.summary', 0], ['ui.receipt', 1], ['ui.title', 1]])
})

test('requires one message for composed copy in body text and application fields', () => {
  const result = consoleMessages(`
    const body = <p>{(' ' + translate('ui.version'))}{revision}</p>
    const status = revision + (current ? translate('ui.current') : translate('ui.historical'))
    const transition = \`\${previous} → \${next || translate('ui.unknown')}\`
    const title = translate('ui.action', identifier)
    const ready = allowed && translate('ui.ready')
    const text = translateRich('ui.command', <code>{command}</code>)
    const children = <p role="status">{translate('ui.loading')}{name}…</p>
    const field = <label>{translate('ui.name')}<input value={name} />{hint}</label>
    const detail = <>{translate('ui.ready')}{showDetail && <span>{name}</span>}</>
    const link = <a href={base + '/history'}>{translate('ui.history')}</a>
  `, 'feature.tsx')
  assert.equal(result.errors.length, 4)
  assert(result.errors.every((error) => error.includes('with placeholders')))
})

test('matches any catalog language by BCP 47 tag, script and preference order', () => {
  const supported = ['zh-CN', 'zh-TW', 'en', 'fr', 'pt-PT', 'pt-BR']
  const select = (...preferences) => resolveLocale(preferences, supported, 'zh-CN')
  assert.equal(select('zh-HK'), 'zh-TW')
  assert.equal(select('zh-Hant-SG'), 'zh-TW')
  assert.equal(select('ZH-hans', 'en'), 'zh-CN')
  assert.equal(select('en-GB'), 'en')
  assert.equal(select('fr-CA'), 'fr')
  assert.equal(select('pt'), 'pt-BR')
  assert.equal(select('invalid_tag', 'en'), 'en')
  assert.equal(select('ko'), 'zh-CN')
  assert.equal(select(undefined, 'pt-PT', 'pt-BR'), 'pt-PT')
})

test('keeps an explicit script preference and lets a script-less tag match the same language', () => {
  const supported = ['en', 'sr-Cyrl', 'fr']
  assert.equal(resolveLocale(['sr-Latn', 'fr'], supported, 'en'), 'fr')
  assert.equal(resolveLocale(['sr-RS', 'fr'], supported, 'en'), 'sr-Cyrl')
  assert.equal(resolveLocale(['sr', 'fr'], ['en', 'sr-Latn', 'fr'], 'en'), 'sr-Latn')
  assert.equal(resolveLocale(['fr-CA-u-nu-latn', 'en'], supported, 'en'), 'fr')
})

test('prefers a matching language or script catalog to an unrelated region', () => {
  const supported = ['es-MX', 'es', 'zh-TW', 'zh-Hant']
  assert.equal(resolveLocale(['es-ES'], supported, 'es-MX'), 'es')
  assert.equal(resolveLocale(['es-AR'], supported, 'es-MX'), 'es')
  assert.equal(resolveLocale(['zh-Hant-HK'], supported, 'es-MX'), 'zh-Hant')
  assert.equal(resolveLocale(['zh-Hant-HK'], [...supported, 'zh-HK'], 'es-MX'), 'zh-HK')
  assert.equal(resolveLocale(['zh-TW'], supported, 'es-MX'), 'zh-TW')
})

test('build and check share the same catalog constraint', () => {
  const supported = ['zh-TW', 'fr-CA', 'en']
  assert.deepEqual(validateLocales('en', supported), supported)
  for (const invalid of [['en', 'en'], ['en', 'fr-ca'], ['en', 'invalid_tag'], ['en', 'de-u-ca-gregory'], ['fr']]) {
    assert.throws(() => validateLocales('en', invalid), /BCP 47/)
  }
})

test('registers new resource directories automatically with the default locale first', (t) => {
  const directory = mkdtempSync(join(tmpdir(), 'console-locales-'))
  t.after(() => rmSync(directory, { recursive: true, force: true }))
  const root = pathToFileURL(directory + '/')
  for (const locale of ['zh-TW', 'en', 'zh-CN']) mkdirSync(join(directory, locale, 'console'), { recursive: true })
  writeFileSync(join(directory, 'README.md'), '')
  assert.deepEqual(readLocaleRegistry(root, 'zh-CN').resources.map(({ id }) => id), ['zh-CN', 'en', 'zh-TW'])

  const french = join(directory, 'fr', 'console')
  mkdirSync(french, { recursive: true })
  for (const name of ['workspace.json', 'common.json', 'README.md']) writeFileSync(join(french, name), '')
  const { defaultLocale, resources } = readLocaleRegistry(root, 'zh-CN')
  const locales = resources.map(({ id }) => id)
  assert.deepEqual(locales, ['zh-CN', 'en', 'fr', 'zh-TW'])
  assert.equal(resolveLocale(['fr-CA'], locales, defaultLocale), 'fr')
  assert.deepEqual(resources[2], {
    id: 'fr',
    direction: 'ltr',
    startup: new URL('fr/startup.json', root),
    catalogs: [
      { name: 'common.json', url: new URL('fr/console/common.json', root) },
      { name: 'workspace.json', url: new URL('fr/console/workspace.json', root) },
    ],
  })
  assert.throws(() => readLocaleRegistry(root, 'ja'), /BCP 47/)

  const invalid = join(french, 'Extra.JSON')
  writeFileSync(invalid, '')
  assert.throws(() => readLocaleRegistry(root, 'zh-CN'), /Extra\.JSON is not a valid business catalog file/)
  rmSync(invalid)

  mkdirSync(join(directory, 'fr-ca'))
  assert.throws(() => readLocaleRegistry(root, 'zh-CN'), /BCP 47/)
})

test('reads writing direction from the language resource and rejects invalid metadata', (t) => {
  const directory = mkdtempSync(join(tmpdir(), 'console-locale-direction-'))
  t.after(() => rmSync(directory, { recursive: true, force: true }))
  const root = pathToFileURL(directory + '/')
  for (const locale of ['ar', 'en']) mkdirSync(new URL(locale + '/console/', root), { recursive: true })
  const metadata = new URL('ar/locale.json', root)
  writeFileSync(metadata, '{"direction":"rtl"}')
  const directions = () => Object.fromEntries(readLocaleRegistry(root, 'ar').resources.map(({ id, direction }) => [id, direction]))
  assert.deepEqual(directions(), { ar: 'rtl', en: 'ltr' })

  for (const invalid of ['{"direction":"auto"}', '{"direction":"RTL"}', '{}', '{"direction":"rtl","dir":"ltr"}']) {
    writeFileSync(metadata, invalid)
    assert.throws(directions, /locale\.json.*direction/)
  }
})

test('validates and renders reordered or repeated positional placeholders', () => {
  const message = '{{1}}: {{0}} ({{1}})'
  assert.equal(messageArity(message), 2)
  assert.equal(renderMessage(message, ['job-17', 'ready']), 'ready: job-17 (ready)')
  const date = { type: 'time' }
  assert.deepEqual(renderMessageParts(message, ['job-17', date]), [date, ': ', 'job-17', ' (', date, ')'])
  assert.deepEqual(renderMessageParts('{{0}}{{1}}', [date]), [date, '{{1}}'])
  assert.deepEqual(renderMessageParts('Plain text', []), ['Plain text'])
  assert.equal(messageArity('Plain text'), 0)
  for (const invalid of ['{{name}} {{0}}', '{{00}}', '{{1}}', '{{{0}}}', '{{0}} {{']) {
    assert.equal(messageArity(invalid), undefined, invalid)
  }
})

test('build and source checks reject the same incomplete or inconsistent language files', (t) => {
  const directory = mkdtempSync(join(tmpdir(), 'console-locale-catalogs-'))
  t.after(() => rmSync(directory, { recursive: true, force: true }))
  const root = pathToFileURL(directory + '/')
  for (const locale of ['en', 'fr-CA']) {
    mkdirSync(new URL(locale + '/console/', root), { recursive: true })
    writeFileSync(new URL(locale + '/startup.json', root),
      JSON.stringify(Object.fromEntries(startupMessageKeys.map((key) => [key, 'Startup']))))
  }
  const check = () => loadLocaleCatalogs(readLocaleRegistry(root, 'en').resources)
  const english = new URL('en/console/common.json', root)
  const french = new URL('fr-CA/console/common.json', root)
  writeFileSync(english, '{"ui.count":"Count {{0}} ({{1}})"}')
  assert.throws(check, /fr-CA is missing business catalog common\.json/)

  writeFileSync(french, '{"ui.count":""}')
  assert.throws(check, /fr-CA.*common\.json is missing translation ui\.count/)
  writeFileSync(french, '{"ui.count":"Nombre {{0}}"}')
  assert.throws(check, /fr-CA.*interpolation count mismatch for ui\.count/)
  writeFileSync(french, '{"ui.count":"Nombre {{0}} {{1}}","ui.count":"Nombre {{0}} {{1}}"}')
  assert.throws(check, /fr-CA.*common\.json contains duplicate translation keys/)
  writeFileSync(french, '{"ui.count":"Pour {{1}} : {{0}}"}')
  const { startupMessages, businessMessages } = check()
  assert.deepEqual(businessMessages, new Map([['ui.count', 2]]))
  assert.deepEqual([...startupMessages.keys()], ['en', 'fr-CA'])
  assert.equal(startupMessages.get('fr-CA')['console.title'], 'Startup')

  writeFileSync(new URL('en/console/other.json', root), '{"console.title":"Duplicate title"}')
  assert.throws(check, /other\.json translation already defined in another catalog console\.title/)
  rmSync(new URL('en/console/other.json', root))
  writeFileSync(new URL('fr-CA/startup.json', root), '{}')
  assert.throws(check, /fr-CA.*startup\.json is missing startup translation console\.title/)
})

test('keeps unfinished language resources out of the registry until they pass publication checks', async (t) => {
  const directory = mkdtempSync(join(tmpdir(), 'console-locale-scaffold-'))
  t.after(() => rmSync(directory, { recursive: true, force: true }))
  const root = pathToFileURL(join(directory, 'messages') + '/')
  const source = new URL('../src/', root)
  mkdirSync(source)
  writeFileSync(new URL('screen.ts', source), "translate('ui.welcome', name); translate('ui.sign_in')")
  const publish = () => publishLocale('fr-CA', root, 'en', source)
  mkdirSync(new URL('en/console/', root), { recursive: true })
  writeFileSync(new URL('en/startup.json', root), '{"console.title":"Workspace"}')
  writeFileSync(new URL('en/console/common.json', root), '{"ui.welcome":"Welcome, {{0}}"}')
  writeFileSync(new URL('en/console/access.json', root), '{"ui.sign_in":"Sign in"}')

  assert.throws(() => scaffoldLocale('fr-ca', root, 'en'), /BCP 47/)
  assert.throws(() => scaffoldLocale('en', root, 'en'), /language already published/)
  assert.throws(() => scaffoldLocale('fr-CA', root, 'en'), /missing startup translation/)
  await assert.rejects(publish, /language draft does not exist/)

  writeFileSync(new URL('en/startup.json', root),
    JSON.stringify(Object.fromEntries(startupMessageKeys.map((key) => [key, 'Startup']))))
  const draft = scaffoldLocale('fr-CA', root, 'en')
  assert.deepEqual(draft, new URL('../drafts/fr-CA/', root))
  assert.deepEqual(JSON.parse(readFileSync(new URL('startup.json', draft), 'utf8')),
    Object.fromEntries(startupMessageKeys.map((key) => [key, ''])))
  assert.deepEqual(JSON.parse(readFileSync(new URL('console/common.json', draft), 'utf8')), { 'ui.welcome': '' })
  assert.deepEqual(JSON.parse(readFileSync(new URL('console/access.json', draft), 'utf8')), { 'ui.sign_in': '' })
  assert.throws(() => scaffoldLocale('fr-CA', root, 'en'), /language draft already exists/)
  await assert.rejects(publish, /missing translation console.title/)
  const registered = () => readLocaleRegistry(root, 'en').resources
  assert.deepEqual(registered().map(({ id }) => id), ['en'])
  assert.doesNotThrow(() => loadLocaleCatalogs(registered()))

  writeFileSync(new URL('startup.json', draft),
    JSON.stringify(Object.fromEntries(startupMessageKeys.map((key) => [key, 'Français']))))
  writeFileSync(new URL('console/access.json', draft), '{"ui.sign_in":"Connexion"}')
  const welcome = new URL('console/common.json', draft)
  writeFileSync(welcome, '{"ui.welcome":"Bienvenue"}')
  await assert.rejects(publish, /interpolation count mismatch for ui\.welcome/)
  assert.deepEqual(registered().map(({ id }) => id), ['en'])

  writeFileSync(welcome, '{"ui.welcome":"Bienvenue, {{0}}"}')
  const metadata = new URL('locale.json', draft)
  writeFileSync(metadata, '{"direction":"auto"}')
  await assert.rejects(publish, /locale\.json.*direction/)
  rmSync(metadata)
  const target = await publish()
  assert.deepEqual(target, new URL('fr-CA/', root))
  assert.equal(existsSync(draft), false)
  assert.equal(loadLocaleCatalogs(registered()).startupMessages.get('fr-CA')['console.languageName'], 'Français')
  await assert.rejects(publish, /language already published/)
  assert.deepEqual(readLocaleRegistry(root, 'en').resources.map(({ id }) => id), ['en', 'fr-CA'])
})

test('adds new catalog keys to an existing draft without overwriting its translations', (t) => {
  const directory = mkdtempSync(join(tmpdir(), 'console-locale-sync-'))
  t.after(() => rmSync(directory, { recursive: true, force: true }))
  const root = pathToFileURL(join(directory, 'messages') + '/')
  const source = new URL('en/console/', root)
  mkdirSync(source, { recursive: true })
  writeFileSync(new URL('en/startup.json', root),
    JSON.stringify(Object.fromEntries(startupMessageKeys.map((key) => [key, 'Startup']))))
  writeFileSync(new URL('common.json', source), '{"ui.welcome":"Welcome, {{0}}","ui.legacy":"Legacy"}')

  assert.throws(() => syncLocale('fr', root, 'en'), /language draft does not exist/)
  const draft = scaffoldLocale('fr', root, 'en')
  const french = new URL('console/common.json', draft)
  const translations = '{"ui.welcome":"Bienvenue, {{0}}","ui.legacy":"Ancien"}'
  writeFileSync(french, translations)
  writeFileSync(new URL('common.json', source), '{"ui.welcome":"Welcome, {{0}} {{1}}","ui.logout":"Sign out"}')
  writeFileSync(new URL('assets.json', source), '{"ui.assets":"Assets"}')

  writeFileSync(french, '{"ui.welcome":"First","ui.welcome":"Second"}')
  assert.throws(() => syncLocale('fr', root, 'en'), /contains duplicate translation keys/)
  assert.equal(existsSync(new URL('console/assets.json', draft)), false)
  writeFileSync(french, translations)

  assert.deepEqual(syncLocale('fr', root, 'en'), { draft, addedKeys: 2 })
  assert.deepEqual(JSON.parse(readFileSync(french, 'utf8')), {
    'ui.welcome': 'Bienvenue, {{0}}',
    'ui.legacy': 'Ancien',
    'ui.logout': '',
  })
  assert.deepEqual(JSON.parse(readFileSync(new URL('console/assets.json', draft), 'utf8')), { 'ui.assets': '' })
  assert.deepEqual(syncLocale('fr', root, 'en'), { draft, addedKeys: 0 })
  assert.deepEqual(readLocaleRegistry(root, 'en').resources.map(({ id }) => id), ['en'])
})

test('publishes only when the full catalog set matches the console source', async (t) => {
  const directory = mkdtempSync(join(tmpdir(), 'console-locale-publish-'))
  t.after(() => rmSync(directory, { recursive: true, force: true }))
  const root = pathToFileURL(join(directory, 'messages') + '/')
  const source = new URL('../src/', root)
  mkdirSync(source)
  const screen = new URL('screen.tsx', source)
  const publish = () => publishLocale('fr', root, 'en', source)
  const startup = JSON.stringify(Object.fromEntries(startupMessageKeys.map((key) => [key, 'Startup'])))
  for (const locale of ['en', 'es']) {
    mkdirSync(new URL(locale + '/console/', root), { recursive: true })
    writeFileSync(new URL(locale + '/startup.json', root), startup)
    writeFileSync(new URL(locale + '/console/common.json', root), '{"ui.open":"Open"}')
  }

  const draft = scaffoldLocale('fr', root, 'en')
  writeFileSync(new URL('startup.json', draft), startup)
  writeFileSync(new URL('console/common.json', draft), '{"ui.open":"Ouvrir"}')
  const spanish = new URL('es/console/common.json', root)
  writeFileSync(spanish, '{"ui.open":""}')
  await assert.rejects(publish, /es.*common\.json is missing translation ui\.open/)
  assert.equal(existsSync(draft), true)
  assert.equal(existsSync(new URL('fr/', root)), false)

  writeFileSync(spanish, '{"ui.open":"Abrir"}')
  writeFileSync(screen, "translate('ui.open'); translate('ui.close')")
  await assert.rejects(publish, /default language is missing translation ui\.close/)
  writeFileSync(screen, "translate('ui.open', item)")
  await assert.rejects(publish, /default language interpolation does not match the call for ui\.open/)
  writeFileSync(screen, "translate('ui.open'); const label = <span>Open</span>")
  await assert.rejects(publish, /UI text must go into a language resource file/)
  writeFileSync(screen, '')
  await assert.rejects(publish, /default language contains an unused translation ui\.open/)
  assert.equal(existsSync(draft), true)
  assert.equal(existsSync(new URL('fr/', root)), false)

  writeFileSync(screen, "translate('ui.open')")
  assert.deepEqual(await publish(), new URL('fr/', root))
})
