import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

export function validateVersion(version) {
  assert.match(version ?? '', /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-[a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)*)?$/, 'Expected vX.Y.Z or a valid prerelease version')
  const suffix = version.slice(version.indexOf('-') + 1)
  if (version.includes('-')) {
    assert.ok(!suffix.split('.').some(part => /^0\d+$/.test(part)), 'Numeric prerelease identifiers cannot have leading zeros')
  }
}

export function validateCLIEvent(version, revision, dirty, event) {
  validateVersion(version)
  assert.ok(/^v[01]\./.test(version), 'The CLI module has no major version suffix')
  assert.ok(!dirty, 'Release builds require a clean working tree')
  assert.equal(event.GITHUB_SHA, revision, 'Checked-out commit does not match the release event')
  assert.equal(event.GITHUB_REF, 'refs/tags/cmd/plumego/' + version, 'Expected the matching CLI tag')
}

export function releaseNotes(source, version) {
  validateVersion(version)
  const sections = source.split(/^## /m).slice(1)
  const matches = sections.filter(section => {
    const heading = section.split(/\r?\n/, 1)[0]
    const name = /^\[([^\]]+)\](?:\s+-\s+.+)?$/.exec(heading)?.[1]
    return name === version.slice(1) || name === version
  })
  assert.equal(matches.length, 1, 'Expected one matching changelog section')
  const notes = matches[0].split(/\r?\n/).slice(1).join('\n').trim()
  assert.match(notes, /^(?!#).*\S/m, 'Release section has no content')
  return notes
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  console.log(releaseNotes(readFileSync(new URL('../../CHANGELOG.md', import.meta.url), 'utf8'), process.argv[2]))
}
