import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'
import { readRecoverySummary, recoverySummary, type LocalOperation } from '../api'
import { ConnectorPreflightPanel } from '../ConnectorPreflightPanel'
import { defineConnectorPreflight } from '../connector-preflight-api'

const digest = z.string().regex(/^[a-f0-9]{64}$/u)
const name = z.string().regex(/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/u)
const version = z.string().regex(/^[a-z0-9][a-z0-9._-]{0,63}$/u)
const targets = z.record(digest, z.strictObject({
  name, version, generation: digest, recovery: recoverySummary.omit({ catalog_generation: true }),
})).refine((entries) => Object.keys(entries).length <= 8)

const api = defineConnectorPreflight('site-recovery', targets, (plan) =>
  plan.kind === 'site-recovery-drill' && Boolean(readRecoverySummary(plan.manifest)?.catalog_generation))

export function SiteRecoveryPanel({ connector, saved }: { connector: string; saved: (operation: LocalOperation) => void }) {
  return <ConnectorPreflightPanel connector={connector} saved={saved} api={api}
    labels={{
      title: translate('site_recovery.title'),
      empty: translate('site_recovery.empty'),
      target: translate('site_recovery.target'),
      prepare: translate('site_recovery.prepare'),
      waiting: translate('site_recovery.waiting'),
      ineligible: translate('site_recovery.ineligible'),
      unavailable: translate('site_recovery.unavailable'),
    }}
    option={({ name, version, recovery }) => translate('site_recovery.option', name, version, recovery.point_id,
      recovery.mode === 'native-lnmp' ? translate('site_recovery.native') : translate('site_recovery.compose'))} />
}
