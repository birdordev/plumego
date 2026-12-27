import assert from 'node:assert/strict'
import test from 'node:test'
import { modulePath, verifyInventory, verifySelection } from './local-module.mjs'

test('consumer evidence requires the actual pinned module without replacement', () => {
  const mod = { Path: modulePath, Version: 'v1.0.0' }
  assert.equal(verifySelection(mod, mod.Version), mod.Version)
  assert.throws(() => verifySelection(mod, 'v2.0.0'), /version/)
  assert.throws(() => verifySelection({ ...mod, Replace: { Path: '../' } }, mod.Version), /replacement/)
})

test('a missing or empty business probe invalidates the inventory', () => {
  assert.throws(() => verifyInventory(['a', 'b'], { a: '/a' }), /inventory/)
  assert.throws(() => verifyInventory(['a'], { a: '' }))
})
