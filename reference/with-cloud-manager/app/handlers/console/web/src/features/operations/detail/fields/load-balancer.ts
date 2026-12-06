import { translate } from '@/shared/i18n/runtime'
import type { DetailField } from '@/shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function loadBalancerOperationFields(op: OperationDetail): DetailField[] {
  const fields: DetailField[] = [];
  if (op.load_balancer_tls_policy_intent) {
    const { product, listener_id, current_policy, policy, tencent_tls } = op.load_balancer_tls_policy_intent;
    fields.push([translate('ui.products'), product]);
    if (listener_id) fields.push([translate('ui.listener'), listener_id]);
    if (tencent_tls) fields.push([translate('ui.tencent_clb_tls_binding'), translate('ui.tencent_clb_tls_scope')]);
    fields.push([translate('ui.load_balancer_tls_current_policy'), current_policy || translate('ui.tencent_clb_tls_unbound')],
      [translate('ui.load_balancer_tls_new_policy'), policy || translate('ui.tencent_clb_tls_unbound')]);
    if (tencent_tls?.protocols) fields.push([translate('ui.tencent_clb_tls_protocols'), tencent_tls.protocols]);
    if (tencent_tls?.ciphers) fields.push([translate('ui.tencent_clb_tls_ciphers'), tencent_tls.ciphers]);
  }
  if (op.load_balancer_backend_attach_intent) {
    const { target_group_id, instance_id, instance_revision, port, member_key, ownership_revision } = op.load_balancer_backend_attach_intent;
    fields.push([translate('ui.backend_group'), target_group_id], [translate('ui.source_instance_attribution_version'), `${instance_id} / ${instance_revision}`], [translate('ui.backend'), port],
      [translate('ui.initial_weight'), 0], [translate('ui.load_balance_attribution_version'), ownership_revision]);
    if (member_key) fields.push([translate('ui.designation_of_members'), member_key]);
  }
  if (op.load_balancer_backend_detach_intent) {
    const { target_group_id, member_key, ownership_revision } = op.load_balancer_backend_detach_intent;
    fields.push([translate('ui.backend_group'), target_group_id], [translate('ui.designation_of_members'), member_key], [translate('ui.ownership_revision'), ownership_revision]);
  }
  if (op.load_balancer_backend_weight_intent) {
    const { target_group_id, member_key, current_weight, weight, ownership_revision } = op.load_balancer_backend_weight_intent;
    fields.push([translate('ui.backend_group'), target_group_id], [translate('ui.designation_of_members'), member_key], [translate('ui.original_weight'), current_weight], [translate('ui.new_weight'), weight], [translate('ui.ownership_revision'), ownership_revision]);
  }
  if (op.load_balancer_rename_intent) {
    const { product, listener_id, target_group_id, current_name, name, ownership_revision } = op.load_balancer_rename_intent;
    if (listener_id) fields.push([translate('ui.listener'), listener_id]);
    if (target_group_id) fields.push([translate('ui.backend_group'), target_group_id]);
    fields.push([translate('ui.products'), product], [translate('ui.original_name'), current_name || translate('ui.unnamed')], [translate('ui.new_name'), name], [translate('ui.ownership_revision'), ownership_revision]);
  }
  return fields;
}
