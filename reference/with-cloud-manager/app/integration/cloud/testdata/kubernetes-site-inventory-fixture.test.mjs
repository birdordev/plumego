import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { existsSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'

const fixture = fileURLToPath(new URL('./kubernetes-site-inventory-fixture.mjs', import.meta.url))

function runFixture(t, server, ...args) {
  const root = mkdtempSync(join(tmpdir(), 'plumego-kubernetes-fixture-'))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const kubeconfig = join(root, 'kubeconfig')
  const destination = join(root, 'credentials')
  writeFileSync(kubeconfig, '')
  const stub = [
    '#!/bin/sh',
    'shift 4',
    'case "$*" in',
    '  config*server*) printf "%s" "$FIXTURE_SERVER" ;;',
    '  config*certificate*) printf "%s" "$FIXTURE_CA" ;;',
    '  "get --raw /version") printf \'{"gitVersion":"v1.32.0"}\' ;;',
    '  "get namespace "*) printf "cluster-uid" ;;',
    '  *"get serviceaccount "*) printf "uid-%s" "$5" ;;',
    '  *"create token "*) printf "token-%s" "$5"; touch "$FIXTURE_TOKEN_MARKER" ;;',
    '  *) exit 1 ;;',
    'esac',
  ].join('\n')
  writeFileSync(join(root, 'kubectl'), stub, { mode: 0o700 })
  const tokenMarker = join(root, 'issued')
  const result = spawnSync(process.execPath, [fixture, kubeconfig, destination, ...args], {
    encoding: 'utf8',
    env: {
      ...process.env,
      PATH: root + ':' + process.env.PATH,
      FIXTURE_SERVER: server,
      FIXTURE_CA: Buffer.from('-----BEGIN CERTIFICATE-----').toString('base64'),
      FIXTURE_TOKEN_MARKER: tokenMarker,
    },
  })
  if (result.error) throw result.error
  return { result, tokenMarker, destination }
}

test('uses scoped readers and stores their credentials in private files', (t) => {
  const { result } = runFixture(t, 'https://127.0.0.1:6443', '--only-storage-classes')
  assert.equal(result.status, 0, result.stderr)
  const path = result.stdout.trim()
  const { profile, git_version: version } = JSON.parse(readFileSync(path, 'utf8'))
  const reader = JSON.parse(readFileSync(profile.storage_class_reader, 'utf8'))
  assert.equal(version, 'v1.32.0')
  assert.equal(profile.identity_uid, 'cluster-uid')
  assert.equal(profile.storage_reader, undefined)
  assert.equal(reader.service_account.name, 'storage-class-reader')
  assert.notEqual(profile.bearer_token_file, reader.bearer_token_file)
  assert.equal(readFileSync(reader.bearer_token_file, 'utf8'), 'token-storage-class-reader\n')
  for (const file of [path, profile.bearer_token_file, profile.storage_class_reader, reader.bearer_token_file]) {
    assert.equal(statSync(file).mode & 0o777, 0o600)
  }
})

test('rejects a remote endpoint before issuing credentials', (t) => {
  const { result, tokenMarker, destination } = runFixture(t, 'https://192.0.2.10:6443')
  assert.equal(result.status, 1)
  assert.match(result.stderr, /回环 HTTPS/)
  assert.equal(existsSync(tokenMarker), false)
  assert.equal(existsSync(destination), false)
})
