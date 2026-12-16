import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { PreflightResult } from '../PreflightResult'
import { useConnectorPreflight } from '../useConnectorPreflight'
import { operationActionLabel } from '../labels'
import { nativeLNMPModeLabel } from '../native-lnmp'
import type { LocalOperation } from '../api'
import { nativeLNMPAPI, type NativeLNMPCatalog } from './api'

type Props = { connector: string; saved: (operation: LocalOperation) => void }

export function NativeLNMPPanel(props: Props) {
  const [revision, refresh] = useState(0)
  return <section>
    <h3>{translate('delivery.lnmp_release')}</h3>
    <button type="button" onClick={() => refresh((value) => value + 1)}>{translate('ui.refresh_list')}</button>
    <NativeLNMPCatalogForm key={props.connector + ':' + revision} {...props} />
  </section>
}

function NativeLNMPCatalogForm(props: Props) {
  const result = useResourceRead(props.connector, nativeLNMPAPI.targets)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  if (!Object.keys(result.data).length) return <p role="status">{translate('delivery.lnmp_no_targets')}</p>
  return <NativeLNMPForm {...props} catalog={result.data} />
}

function NativeLNMPForm({ connector, saved, catalog }: Props & { catalog: NativeLNMPCatalog }) {
  const [profile, setProfile] = useState('')
  const [requestedAction, setAction] = useState('')
  const flow = useConnectorPreflight(connector, nativeLNMPAPI, saved)
  const { waiting, error, reset } = flow
  const running = flow.running || flow.unconfirmed
  const target = catalog[profile]
  const action = target?.actions.find((value) => value === requestedAction)

  function prepare(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!target || !action) return
    void flow.prepare(() => ({ profile, generation: target.generation, action }))
  }

  return <>
    <form className="filters" onSubmit={prepare}>
      <label>{translate('delivery.lnmp_select_release')}
        <select required value={profile} disabled={running}
          onChange={(event) => { setProfile(event.currentTarget.value); setAction(''); reset() }}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {Object.entries(catalog).sort(([, left], [, right]) =>
            left.site.localeCompare(right.site) || left.version.localeCompare(right.version)).map(([key, item]) =>
            <option key={key} value={key}>{translate('delivery.lnmp_target_option', item.site,
              item.plan.current_version ?? '—', item.version, nativeLNMPModeLabel(item.plan.mode))}</option>)}
        </select>
      </label>
      <label>{translate('ui.operation')}
        <select required value={requestedAction} disabled={!target || running}
          onChange={(event) => { setAction(event.currentTarget.value); reset() }}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {target?.actions.map((item) => <option key={item} value={item}>{operationActionLabel('site-native-lnmp-release', item)}</option>)}
        </select>
      </label>
      <button type="submit" disabled={!action || running || waiting && !error}>{translate('delivery.lnmp_preflight')}</button>
    </form>
    <PreflightResult flow={flow} labels={{
      waiting: translate('delivery.lnmp_waiting'),
      ineligible: translate('delivery.lnmp_ineligible'),
      unavailable: translate('delivery.lnmp_unavailable'),
    }} />
  </>
}
