import { translate } from '../../../shared/i18n/runtime'
import type { DetailField } from '../../../shared/components/DetailFields'

export function capacityFields(capacity: { vcpu: number; memory_mib: number; disk_mib: number; gpu: number }): DetailField[] {
  return [['vCPU', capacity.vcpu], [translate('ui.memory_mib'), capacity.memory_mib], [translate('ui.disk_mib'), capacity.disk_mib], ['GPU', capacity.gpu]]
}
