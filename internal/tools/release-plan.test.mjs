import assert from 'node:assert/strict'
import test from 'node:test'
import { releaseNotes, validateVersion } from './release-plan.mjs'

test('Match exact version headings, preserve subheadings, and support historical formats', () => {
  const changelog = '## [Unreleased]\nPending\n## [1.2.30]\nOther\n## [1.2.3] - 2026-01-01\n### Added\n- Delivered\n## [v1.2.3-rc.1]\nCandidate'
  assert.equal(releaseNotes(changelog, 'v1.2.3'), '### Added\n- Delivered')
  assert.equal(releaseNotes(changelog.replaceAll('\n', '\r\n'), 'v1.2.3-rc.1'), 'Candidate')
})

test('Reject empty or duplicate sections, invalid versions, and partial matches', () => {
  for (const source of ['## [1.2.3]\n### Added\n', '## [1.2.30]\nOther', '## [1.2.3]\na\n## [v1.2.3]\nb']) {
    assert.throws(() => releaseNotes(source, 'v1.2.3'))
  }
  for (const version of ['v01.2.3', 'v1.2.3-rc.01', 'v1.2.3-', 'v1x2x3', 'Unreleased', 'cmd/plumego/v1.0.0']) {
    assert.throws(() => validateVersion(version))
  }
})
