import { useState } from 'react'
import { ConsoleRequestError } from '../../../shared/api/requests'
import { DetailFields } from '../../../shared/components/DetailFields'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { setDetailNotice } from '../../../shared/detail/store'
import { translate } from '../../../shared/i18n/runtime'
import { assetsCollection } from '../inventory/collection'
import type { Asset } from '../types'
import { assignOwnership } from './api'
import { ownershipLabels } from './labels'

type Props = { asset: Asset; base: string; projects: string[]; stamp: number; signal: AbortSignal }

export default function OwnershipPanel({ asset, base, projects, stamp, signal }: Props) {
  const [saved, setSaved] = useState<Awaited<ReturnType<typeof assignOwnership>>>()
  const [stale, setStale] = useState(false)

  async function submit(form: FormData) {
    const project = form.get('project')
    if (typeof project !== 'string' || !projects.includes(project)) throw new Error(translate('ui.asset_ownership_choose_project'))
    try {
      return await assignOwnership(base, asset, project, signal)
    } catch (error) {
      if (!signal.aborted && error instanceof ConsoleRequestError && error.status === 412) {
        setStale(true)
        void assetsCollection.refresh()
      }
      throw error
    }
  }

  return <>
    <DetailFields fields={[
      [translate('ui.resources'), asset.name && asset.name !== asset.id ? translate('ui.asset_ownership_named_asset', asset.name, asset.id) : asset.id],
      [translate('ui.account'), asset.account],
      [translate('ui.region'), asset.region || undefined],
      [translate('ui.owning_project'), saved?.project ?? asset.project],
      [translate('ui.asset_ownership'), ownershipLabels.get(saved ? 'manual' : asset.ownership_source ?? '')],
      [translate('ui.ownership_revision'), saved?.revision ?? asset.ownership_revision],
    ]} />
    {stale && <p>{translate('ui.asset_ownership_reopen')}</p>}
    {!saved && !stale && <DetailForm stamp={stamp} submitLabel={translate('ui.asset_ownership_confirm')} onSubmit={submit} onSaved={(result) => {
      setSaved(result)
      setDetailNotice(stamp, translate('ui.asset_ownership_saved', result.project, result.revision))
      void assetsCollection.refresh()
    }}>
      <p>{translate('ui.asset_ownership_transfer_help')}</p>
      {asset.ownership_source === 'pending' && <p>{translate('ui.asset_ownership_confirm_help')}</p>}
      <label>{translate('ui.asset_ownership_target')}
        <select name="project" required defaultValue="">
          <option value="">{translate('ui.asset_ownership_choose_project')}</option>
          {projects.map((id) => <option key={id} value={id}>{id}</option>)}
        </select>
      </label>
    </DetailForm>}
  </>
}
