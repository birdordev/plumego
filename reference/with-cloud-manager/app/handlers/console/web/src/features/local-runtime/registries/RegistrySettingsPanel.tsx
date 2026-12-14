import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'
import { canonicalRegistryAuthority, changeRegistrySettings, readRegistrySettings, type RegistrySettings } from './api'

type Props = { connector: string; admin: boolean }

export function RegistrySettingsPanel({ connector, admin }: Props) {
  const target = connector + '/registry-settings'
  const [refresh, setRefresh] = useState(0)
  const [outcome, setOutcome] = useState('')
  return <section aria-label={translate('registries.title')}>
    <div className="row-actions">
      <h3>{translate('registries.title')}</h3>
      <button type="button" onClick={() => { setOutcome(''); setRefresh((value) => value + 1) }}>
        {translate('ui.refresh_snapshot')}
      </button>
    </div>
    {outcome && <p role="status">{outcome}</p>}
    <RegistrySettingsLoader key={target + ':' + refresh} target={target} admin={admin} onChanged={(message) => {
      setOutcome(message)
      setRefresh((value) => value + 1)
    }} />
  </section>
}

function RegistrySettingsLoader({ target, admin, onChanged }: {
  target: string; admin: boolean; onChanged: (message: string) => void
}) {
  const result = useResourceRead(target, readRegistrySettings)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  return <RegistrySettingsList settings={result.data} admin={admin} target={target} onChanged={onChanged} />
}

function RegistrySettingsList({ target, admin, settings, onChanged }: {
  target: string; admin: boolean; settings: RegistrySettings; onChanged: (message: string) => void
}) {
  const [selected, setSelected] = useState('')
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const paused = new Set(settings.paused)
  const actions = new Set([
    ...settings.profiles.map((profile) => canonicalRegistryAuthority(profile.authority)),
    ...paused,
  ])
  const editable = admin && settings.status !== 'revoked'
  async function apply() {
    setPending(true)
    setError('')
    try {
      const pause = !paused.has(selected)
      await changeRegistrySettings(target, settings.revision, selected, pause)
      onChanged(pause ? translate('registries.paused_notice', selected) : translate('registries.resumed_notice', selected))
    } catch (reason: unknown) {
      setError(requestErrorMessage(reason))
    } finally {
      setPending(false)
    }
  }

  return <>
    <p>{translate('ui.operation_backlog_observed_at', dateText(settings.observed_at))}</p>
    {settings.status !== 'online' && <p role="status">{translate('registries.stale')}</p>}
    {settings.profiles.length > 0 ? <ConsoleTable columns={[translate('ui.name'), translate('registries.authority'),
      translate('registries.credential_status'), translate('registries.consumers')]} rows={settings.profiles.map((profile) => ({
      key: profile.name,
      cells: [profile.name, <code>{profile.authority}</code>,
        profile.ready ? translate('registries.credential_valid') : translate('registries.credential_unavailable'),
        profile.consumers?.length ? <ul>{profile.consumers.map((entry) =>
          <li key={[entry.runtime, entry.kind, entry.name, entry.kind === 'compose' ? entry.version : ''].join('/')}>
            {entry.kind === 'compose'
              ? translate('registries.compose_consumer', entry.runtime === 'docker' ? 'Docker' : 'Podman', entry.name, entry.version)
              : translate('registries.engine_consumer', entry.runtime === 'docker' ? 'Docker' : 'Podman', entry.name)}
          </li>)}</ul> : translate('registries.unused'),
      ],
    }))} /> : <p>{translate('registries.empty')}</p>}
    {actions.size > 0 && <>
      <h4>{translate('registries.pull_policy')}</h4>
      <ConsoleTable columns={[translate('registries.authority'), translate('ui.status'), translate('ui.operation')]}
        rows={[...actions].sort().map((authority) => ({
          key: authority,
          cells: [<code>{authority}</code>, paused.has(authority) ? translate('registries.paused') : translate('registries.allowed'),
            editable ? <button type="button" disabled={pending} aria-pressed={authority === selected}
              onClick={() => { setSelected(authority); setError('') }}>
              {paused.has(authority) ? translate('registries.resume') : translate('registries.pause')}
            </button> : null,
          ],
        }))} />
    </>}
    {editable && selected && <fieldset disabled={pending}>
      <legend>{paused.has(selected) ? translate('registries.confirm_resume', selected) : translate('registries.confirm_pause', selected)}</legend>
      <button type="button" onClick={() => { void apply() }}>
        {paused.has(selected) ? translate('registries.resume') : translate('registries.pause')}
      </button>
      <button type="button" onClick={() => { setSelected(''); setError('') }}>{translate('registries.cancel')}</button>
    </fieldset>}
    {error && <p role="alert">{error}</p>}
  </>
}
