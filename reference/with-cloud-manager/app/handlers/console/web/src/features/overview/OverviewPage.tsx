import { translate } from '../../shared/i18n/runtime'
import { useState } from 'react'
import { ConsoleIcon } from '../../shared/components/ConsoleIcon'
import { siteFreshnessScope } from '../governance/freshness/api'
import { InventoryCoverage } from './InventoryCoverage'
import { OverviewActivity } from './OverviewActivity'
import type { WorkspaceLink } from './navigation'
import { useOverview } from './useOverview'
import './styles.css'

type Props = { base: string; admin: boolean; link: WorkspaceLink; expireSession: () => void }

export default function OverviewPage(props: Props) {
  const [revision, setRevision] = useState(0)
  const reload = () => setRevision((value) => value + 1)
  return <div className="overview">
    <div className="overview-toolbar">
      <a {...props.link('assets')}><ConsoleIcon name="assets" />{translate('ui.view_resource_list')}</a>
      <a {...props.link('inventory-freshness', new URLSearchParams({ scope: siteFreshnessScope }).toString())}>
        <ConsoleIcon name="time" />{translate('ui.site_inventory_scope')}</a>
      <button className="workspace-refresh" type="button" onClick={reload}>
        <ConsoleIcon name="refresh" />{translate('ui.refresh_overview')}</button>
    </div>
    <OverviewData key={revision} {...props} onReload={reload} />
  </div>
}

function OverviewData({ base, admin, link, expireSession, onReload }: Props & { onReload: () => void }) {
  const { freshness, operations, alerts } = useOverview(base, admin, expireSession)
  return <>
    <InventoryCoverage result={freshness} link={link} />
    <OverviewActivity operations={operations} alerts={alerts} link={link} onReload={onReload} />
  </>
}
