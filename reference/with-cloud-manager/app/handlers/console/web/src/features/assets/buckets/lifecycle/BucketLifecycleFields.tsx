import { DetailFields } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import type { BucketLifecycleSummary } from './schema'

export const lifecycleStatusLabels = {
  unconfigured: translate('ui.bucket_lifecycle_unconfigured'),
  inactive: translate('ui.bucket_lifecycle_inactive'),
  active: translate('ui.bucket_lifecycle_active'),
}

export function BucketLifecycleFields({ summary }: { summary: BucketLifecycleSummary }) {
  return <DetailFields fields={[
    [translate('ui.bucket_lifecycle_enabled_rules'), String(summary.enabled_rules)],
    [translate('ui.bucket_lifecycle_disabled_rules'), String(summary.disabled_rules)],
    [translate('ui.bucket_lifecycle_current_expiration'), String(summary.current_expiration_rules)],
    [translate('ui.bucket_lifecycle_previous_expiration'), String(summary.previous_expiration_rules)],
    [translate('ui.bucket_lifecycle_delete_marker'), String(summary.delete_marker_rules)],
    [translate('ui.bucket_lifecycle_transition'), String(summary.transition_rules)],
    [translate('ui.bucket_lifecycle_multipart_cleanup'), String(summary.multipart_cleanup_rules)],
  ]} />
}
