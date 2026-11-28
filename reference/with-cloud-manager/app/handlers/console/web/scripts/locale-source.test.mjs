import assert from 'node:assert/strict'
import test from 'node:test'
import { consoleMessages } from './locale-source.mjs'
import { resolveLocale, validateLocales } from '../src/shared/i18n/match-locale.mjs'

test('收集页面消息键和插值参数', () => {
  const result = consoleMessages(`
    const button = <button aria-label={translate('ui.open')}>{translate('ui.open')}</button>
    const status = translate('ui.version', version, statusLabel)
  `, 'feature.tsx')
  assert.deepEqual([...result.messages], [['ui.open', 0], ['ui.version', 2]])
  assert.deepEqual(result.errors, [])
})

test('拒绝界面内的中文文案和动态键，保留协议键', () => {
  const result = consoleMessages(`
    const payload = { '协议字段': true }
    const allowed = payload['协议字段']
    const header = <p aria-label="当前状态">详情</p>
    const title = translate(currentKey)
    const invalid = translate('ui.open', count) + translate('ui.open')
  `, 'feature.tsx')
  assert.equal(result.errors.length, 4)
})

test('按 BCP 47 标签、文字系统和偏好顺序匹配清单中的任何语言', () => {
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

test('保留显式的文字系统偏好，并允许没有指定文字系统的标签匹配同一种语言', () => {
  const supported = ['en', 'sr-Cyrl', 'fr']
  assert.equal(resolveLocale(['sr-Latn', 'fr'], supported, 'en'), 'fr')
  assert.equal(resolveLocale(['sr-RS', 'fr'], supported, 'en'), 'sr-Cyrl')
  assert.equal(resolveLocale(['sr', 'fr'], ['en', 'sr-Latn', 'fr'], 'en'), 'sr-Latn')
  assert.equal(resolveLocale(['fr-CA-u-nu-latn', 'en'], supported, 'en'), 'fr')
})

test('构建与检查共用语言清单约束', () => {
  const supported = ['zh-TW', 'fr-CA', 'en']
  assert.deepEqual(validateLocales('en', supported), supported)
  for (const invalid of [['en', 'en'], ['en', 'fr-ca'], ['en', 'invalid_tag'], ['en', 'de-u-ca-gregory'], ['fr']]) {
    assert.throws(() => validateLocales('en', invalid), /BCP 47/)
  }
})
