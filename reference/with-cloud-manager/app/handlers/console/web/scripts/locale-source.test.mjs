import assert from 'node:assert/strict'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { discoverLocales } from './locale-registry.mjs'
import { consoleMessages } from './locale-source.mjs'
import { resolveLocale, validateLocales } from '../src/shared/i18n/match-locale.mjs'

test('collects page message keys and interpolation arity', () => {
  const result = consoleMessages(`
    const button = <button aria-label={translate('ui.open')}>{translate('ui.open')}</button>
    const status = translate('ui.version', version, statusLabel)
  `, 'feature.tsx')
  assert.deepEqual([...result.messages], [['ui.open', 0], ['ui.version', 2]])
  assert.deepEqual(result.errors, [])
})

test('rejects inline Chinese text and dynamic keys, keeps protocol keys', () => {
  const result = consoleMessages(`
    const payload = { '协议字段': true }
    const allowed = payload['协议字段']
    const header = <p aria-label="当前状态">详情</p>
    const title = translate(currentKey)
    const invalid = translate('ui.open', count) + translate('ui.open')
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
  for (const locale of ['zh-TW', 'en', 'zh-CN']) mkdirSync(join(directory, locale))
  writeFileSync(join(directory, 'README.md'), '')
  assert.deepEqual(discoverLocales(directory, 'zh-CN'), ['zh-CN', 'en', 'zh-TW'])

  mkdirSync(join(directory, 'fr'))
  const locales = discoverLocales(directory, 'zh-CN')
  assert.deepEqual(locales, ['zh-CN', 'en', 'fr', 'zh-TW'])
  assert.equal(resolveLocale(['fr-CA'], locales, 'zh-CN'), 'fr')
  assert.throws(() => discoverLocales(directory, 'ja'), /BCP 47/)

  mkdirSync(join(directory, 'fr-ca'))
  assert.throws(() => discoverLocales(directory, 'zh-CN'), /BCP 47/)
})
