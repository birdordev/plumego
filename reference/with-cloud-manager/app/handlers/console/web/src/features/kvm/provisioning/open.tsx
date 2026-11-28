import { translate } from '../../../shared/i18n/runtime'
import { lazy, Suspense } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { openDetail } from '../../../shared/detail/store'
import { kvmSitePath } from '../api'
import { draftKey, readDraft } from './draft'
import type { Draft, HostOption } from './schema'

const ProvisioningHosts = lazy(() => import('./ProvisioningHosts'))
const ProvisioningForm = lazy(() => import('./ProvisioningForm'))
const ProvisioningProgress = lazy(() => import('./ProvisioningProgress'))

type Context = { base: string; principal: string; site?: string; openVM: (site: string, vm: string) => void }

export function openProvisioning(context: Context) {
  const storageKey = draftKey(context.base, context.principal)
  let draft: Draft | undefined
  try {
    draft = readDraft(storageKey)
  } catch (error) {
    openDetail(translate('ui.create_kvm_virtual_machine'), () => <p role="alert">{requestErrorMessage(error)}</p>)
    return
  }
  if (draft) {
    openProgress(context, storageKey, draft)
    return
  }
  openDetail(translate('ui.select_kvm_host'), (_stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.loading_host')}</p>}>
    <ProvisioningHosts base={context.base} site={context.site} signal={signal} refresh={() => openProvisioning(context)}
      select={(host) => openConfig(context, storageKey, host)} />
  </Suspense>)
}

function openConfig(context: Context, storageKey: string, host: HostOption) {
  openDetail(translate('ui.configure_kvm_virtual_machine'), (stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.loading_creation_form')}</p>}>
    <ProvisioningForm host={host} sitePath={kvmSitePath(context.base, host.site)} storageKey={storageKey} stamp={stamp} signal={signal}
      back={() => openProvisioning(context)} next={(draft) => openProgress(context, storageKey, draft)} />
  </Suspense>)
}

function openProgress(context: Context, storageKey: string, draft: Draft) {
  openDetail(translate('ui.kvm_virtual_machine_create_save'), (stamp, signal) => <Suspense fallback={<p role="status">{translate('ui.loading_application_state')}</p>}>
    <ProvisioningProgress draft={draft} storageKey={storageKey} sitePath={kvmSitePath(context.base, draft.site)} stamp={stamp} signal={signal}
      resume={(next) => openProgress(context, storageKey, next)} restart={() => openProvisioning(context)}
      openVM={(id) => context.openVM(draft.site, id)} />
  </Suspense>)
}
