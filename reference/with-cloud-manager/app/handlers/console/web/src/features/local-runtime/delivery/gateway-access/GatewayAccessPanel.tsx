import { useState } from 'react'
import { downloadBlob } from '@/shared/api/download'
import { translate } from '@/shared/i18n/runtime'
import { PolicyFields } from './PolicyFields'
import { compilePolicy, gatewayCandidate, gatewayProfileLimit, readGatewayProfile, scopeDraft, type PolicyDraft } from './profile'

type GatewayProfile = NonNullable<ReturnType<typeof readGatewayProfile>>

export function GatewayAccessPanel() {
  const [profile, setProfile] = useState<GatewayProfile>()
  const [reading, setReading] = useState(false)
  const [failed, setFailed] = useState(false)

  async function read(file: File) {
    setProfile(undefined)
    setFailed(false)
    setReading(true)
    try {
      const loaded = file.size <= gatewayProfileLimit ? readGatewayProfile(await file.text()) : undefined
      setProfile(loaded)
      setFailed(!loaded)
    } catch {
      setFailed(true)
    } finally {
      setReading(false)
    }
  }

  return <section>
    <h3>{translate('gateway_access.title')}</h3>
    <p>{translate('gateway_access.import_help')}</p>
    <label>{translate('gateway_access.import')}
      <input type="file" accept=".json,application/json" disabled={reading} onChange={(event) => {
        const file = event.currentTarget.files?.[0]
        event.currentTarget.value = ''
        if (file) void read(file)
      }} />
    </label>
    {failed ? <p role="alert">{translate('gateway_access.invalid_profile')}</p> : null}
    {profile ? <GatewayPolicyEditor profile={profile} /> : null}
  </section>
}

function scopeName(scope: string) {
  return scope || translate('gateway_access.global')
}

function GatewayPolicyEditor({ profile }: { profile: GatewayProfile }) {
  const [scope, setScope] = useState('')
  const [version, setVersion] = useState('')
  const [changes, setChanges] = useState(new Map<string, PolicyDraft>())
  const [downloadFailed, setDownloadFailed] = useState(false)
  const splitTLS = Boolean(profile.tls_ingress)
  const original = scopeDraft(profile, scope)
  const draft = changes.get(scope) ?? original
  const current = compilePolicy(draft, splitTLS)
  const invalidScopes = [...changes].filter(([, value]) => compilePolicy(value, splitTLS) === undefined)
  const candidate = gatewayCandidate(profile, version, changes)

  return <>
    <p>{translate('gateway_access.profile', profile.name, profile.version)}</p>
    <label>{translate('gateway_access.version')}
      <input value={version} maxLength={64} onChange={(event) => setVersion(event.target.value)} />
    </label>
    <label>{translate('gateway_access.scope')}
      <select value={scope} onChange={(event) => setScope(event.target.value)}>
        <option value="">{scopeName('')}</option>
        {profile.sites.map((site) => <option value={site.domain} key={site.domain}>{site.domain}</option>)}
      </select>
    </label>
    <PolicyFields draft={draft} splitTLS={splitTLS} update={(value) => setChanges((old) => new Map(old).set(scope, value))} />
    <button type="button" disabled={!changes.has(scope)} onClick={() => setChanges((old) => {
      const kept = new Map(old)
      kept.delete(scope)
      return kept
    })}>{translate('gateway_access.reset')}</button>
    {invalidScopes.length ? <p role="alert">{translate('gateway_access.invalid_policy',
      invalidScopes.map(([key]) => scopeName(key)).join(', '))}</p> : null}
    {changes.has(scope) && current !== undefined ? <details>
      <summary>{translate('gateway_access.preview')}</summary>
      <h4>{translate('gateway_access.before')}</h4>
      <pre>{JSON.stringify(compilePolicy(original, splitTLS), null, 2)}</pre>
      <h4>{translate('gateway_access.after')}</h4>
      <pre>{JSON.stringify(current, null, 2)}</pre>
    </details> : null}
    {candidate ? <p>{translate('gateway_access.changed_scopes', candidate.scopes.map(scopeName).join(', '))}</p> : null}
    <p>{translate('gateway_access.export_help')}</p>
    <button type="button" disabled={!candidate} onClick={() => {
      if (!candidate) return
      setDownloadFailed(false)
      try {
        downloadBlob(new Blob([candidate.raw], { type: 'application/json' }), candidate.filename)
      } catch {
        setDownloadFailed(true)
      }
    }}>{translate('gateway_access.export')}</button>
    {downloadFailed ? <p role="alert">{translate('gateway_access.download_failed')}</p> : null}
  </>
}
