import { translate } from '../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { openDetail } from '../../../shared/detail/store'
import { sessionSnapshot, type Project } from '../../session/store'
import { openColdMigrationReceipt } from '../cold-migration/open'
import { batchPath, planPath } from './api'
import { draftKey, readDraft } from './draft'
import type { Draft, Mode, Source } from './schema'

const EvacuationWorkspace = lazy(() => import('./EvacuationWorkspace'))
const EvacuationEditor = lazy(() => import('./EvacuationEditor'))
const EvacuationSubmission = lazy(() => import('./EvacuationSubmission'))
const PlanReceipt = lazy(() => import('./PlanReceipt'))
const BatchReceipt = lazy(() => import('./BatchReceipt'))

type Context = { target: string; sitePath: string; role: Project['role']; back: () => void }
const fallback = <p role="status">{translate('ui.loading_evacuation_desk')}</p>

export function openEvacuation(context: Context, initialTab: Mode = 'batch') {
  const principal = sessionSnapshot()?.profile.principal ?? ''
  const admin = context.role === 'admin' && principal !== ''
  const keyName = draftKey(context.target, principal)
  let draft: Draft | undefined
  let error: string | undefined
  try {
    if (admin) draft = readDraft(keyName)
  } catch (cause) {
    error = requestErrorMessage(cause)
  }
  openDetail(translate('ui.kvm_host_evacuation'), (_stamp, signal) => <Suspense fallback={fallback}>
    <EvacuationWorkspace target={context.target} signal={signal} initialTab={initialTab} refresh={(tab) => openEvacuation(context, tab)} back={context.back}
      draftError={error} restore={draft ? () => openSubmission(context, keyName, draft) : undefined}
      start={admin && !draft && !error ? (source) => openEditor(context, keyName, source) : undefined}
      open={(mode, id) => openReceipt(context, mode, id)} />
  </Suspense>)
}

function openEditor(context: Context, keyName: string, source: Source) {
  openDetail(source.mode === 'plan' ? translate('ui.registration_of_evacuation_plans') : translate('ui.request_for_evacuation'), (stamp, signal) => <Suspense fallback={fallback}>
    <EvacuationEditor target={context.target} sitePath={context.sitePath} source={source} keyName={keyName} signal={signal} stamp={stamp}
      back={() => openEvacuation(context, source.mode)} review={(draft) => openSubmission(context, keyName, draft)} />
  </Suspense>)
}

function openSubmission(context: Context, keyName: string, draft: Draft) {
  openDetail(translate('ui.checking_evacuation_lists'), (stamp, signal) => <Suspense fallback={fallback}>
    <EvacuationSubmission target={context.target} keyName={keyName} draft={draft} signal={signal} stamp={stamp}
      back={() => openEvacuation(context, draft.mode)} onSaved={(id) => openReceipt(context, draft.mode, id)} />
  </Suspense>)
}

function openReceipt(context: Context, mode: Mode, id: string) {
  const back = () => openEvacuation(context, mode)
  if (mode === 'batch') {
    openBatchReceipt(context, id, back, translate('ui.return_to_evacuation_desk'))
    return
  }
  const refresh = () => openReceipt(context, 'plan', id)
  openDetail(translate('ui.kvm_evacuation_plan_receipt'), (stamp, signal) => <Suspense fallback={fallback}>
    <PlanReceipt target={planPath(context.target, id)} admin={context.role === 'admin'} stamp={stamp} signal={signal}
      back={back} refresh={refresh} openBatch={(batch) => openBatchReceipt(context, batch, refresh, translate('ui.return_to_evacuation_plan'))} />
  </Suspense>)
}

function openBatchReceipt(context: Context, id: string, back: () => void, backLabel: string) {
  const refresh = () => openBatchReceipt(context, id, back, backLabel)
  openDetail(translate('ui.kvm_evacuation_batch_receipt'), (_stamp, signal) => <Suspense fallback={fallback}>
    <BatchReceipt target={batchPath(context.target, id)} signal={signal} refresh={refresh} back={back} backLabel={backLabel}
      openVM={(vm, migration) => openColdMigrationReceipt({ target: context.sitePath + '/vms/' + encodeURIComponent(vm),
        sitePath: context.sitePath, role: context.role }, migration, refresh, translate('ui.return_evacuation_batch'))} />
  </Suspense>)
}
