import { translate } from '../../../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../../../shared/api/requests'
import { useResourceRead } from '../../../../shared/api/useResourceRead'
import { assetsCollection } from '../../inventory/collection'
import type { Asset } from '../../types'
import type { Session } from '../../../session/store'
import { currentReclaimURL, readCurrentReclaim } from './api'
import { ReclaimControls } from './ReclaimControls'
import { ReclaimStatus } from './ReclaimStatus'
import type { Reclaim, TransferredOwnership } from './schema'

type Props = { asset: Asset; project: string; session: Session; stamp: number; signal: AbortSignal; reload: () => void }

export default function ReclaimPanel({ asset, project, session, stamp, signal, reload }: Props) {
  const result = useResourceRead(currentReclaimURL(project, asset), readCurrentReclaim, signal)
  const [saved, setSaved] = useState<Reclaim>()
  const [transfer, setTransfer] = useState<TransferredOwnership>()
  const reclaim = saved ?? (result.state === 'ready' ? result.data.reclaim : null)

  function onTransfer(ownership: TransferredOwnership) {
    setTransfer(ownership)
    void assetsCollection.refresh()
  }

  return <>
    <p>{asset.name || asset.id} · {asset.account} / {asset.region} · <code>{asset.id}</code></p>
    {transfer ? <p role="status">{(translate('ui.moved_to_project') + ' ')}{transfer.project}{(translate('ui.the_new_attribution_version') + ' ')}{transfer.revision}。</p> : <>
      <button type="button" onClick={reload}>{translate('ui.refresh_recovery_status')}</button>
      {result.state === 'loading' ? <p role="status">{translate('ui.reading_recovery_state')}</p> : null}
      {result.state === 'error' ? <p role="alert">{requestErrorMessage(result.error)}</p> : null}
      {result.state === 'ready' ? <>
        {reclaim ? <ReclaimStatus reclaim={reclaim} /> : <p>{translate('ui.there_is_no_ongoing_recovery')}</p>}
        <ReclaimControls asset={asset} project={project} session={session} stamp={stamp} reclaim={reclaim}
          onSaved={setSaved} onTransfer={onTransfer} />
      </> : null}
    </>}
  </>
}
