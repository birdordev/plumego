import { useState } from 'react'
import { PagedResults } from '../../../shared/collection/PagedResults'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { setDetailNotice } from '../../../shared/detail/store'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { translate } from '../../../shared/i18n/runtime'
import { identifier } from '../schema'
import { listEventSources, setEventSource } from './api'

type Props = { target: string; stamp: number; signal: AbortSignal; back: () => void }

export function AccountEventSources({ target, stamp, signal, back }: Props) {
  const [adding, setAdding] = useState(false)
  const [version, setVersion] = useState(0)
  const { busy, run } = useDetailAction(stamp)

  function reload() {
    setDetailNotice(stamp)
    setAdding(false)
    setVersion((value) => value + 1)
  }

  if (adding) return <DetailForm stamp={stamp} submitLabel={translate('ui.grant_inventory_event_source')}
    onSubmit={async (form) => {
      const principal = identifier.safeParse(form.get('principal'))
      if (!principal.success) throw new Error(translate('ui.invalid_inventory_event_source_principal'))
      return setEventSource(target, principal.data, '0', true, signal)
    }} onSaved={reload}>
    <label>{translate('ui.inventory_event_source_principal')}<input name="principal" required maxLength={128} /></label>
    <button type="button" onClick={reload}>{translate('ui.cancel')}</button>
  </DetailForm>

  return <>
    <div className="row-actions">
      <button type="button" disabled={busy} onClick={back}>{translate('ui.return_cloud_account')}</button>
      <button type="button" disabled={busy} onClick={reload}>{translate('ui.refresh_list')}</button>
      <button type="button" disabled={busy} onClick={() => { setDetailNotice(stamp); setAdding(true) }}>
        {translate('ui.grant_inventory_event_source')}
      </button>
    </div>
    <PagedResults key={version} target={target} signal={signal} read={listEventSources}>
      {(items) => items.length ? <ConsoleTable columns={[
        translate('ui.inventory_event_source_principal'), translate('ui.status'),
        translate('ui.version_5f76b2bf'), translate('ui.operation'),
      ]} rows={items.map((item) => ({
        key: item.principal,
        cells: [
          item.principal, item.active ? translate('ui.enabled') : translate('ui.disabled'), item.revision,
          <button type="button" disabled={busy} onClick={() => void run(
            () => setEventSource(target, item.principal, item.revision, !item.active, signal), reload,
          )}>{item.active ? translate('ui.revoke_inventory_event_source') : translate('ui.enable_inventory_event_source')}</button>,
        ],
      }))} /> : <p>{translate('ui.no_inventory_event_sources')}</p>}
    </PagedResults>
  </>
}
