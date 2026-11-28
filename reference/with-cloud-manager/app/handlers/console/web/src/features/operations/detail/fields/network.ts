import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function networkOperationFields(op: OperationDetail): DetailField[] {
  const fields: DetailField[] = [];
  if (op.network_deletion_intent) {
    const { name, ownership_revision, parent_id, parent_revision, rule_removal_confirmed } = op.network_deletion_intent;
    fields.push([translate('ui.account_geographical'), op.account + " / " + op.region], [translate('ui.resource_name'), name], [translate('ui.ownership_revision'), ownership_revision]);
    if (parent_id) fields.push([translate('ui.father_vpc_belonger_version'), parent_id + " / " + parent_revision]);
    if (rule_removal_confirmed) fields.push([translate('ui.rule_deleted'), translate('ui.confirmed_to_delete_all_rules_in_group_at_the_same_time')]);
  }
  if (op.action === "create-subnet" && op.network_intent) {
    const { name, parent_id, parent_revision, cidr, zone } = op.network_intent;
    fields.push([translate('ui.account_geographical'), `${op.account} / ${op.region}`], [translate('ui.subnet_name'), name], [translate('ui.parent_network_attributed_version'), `${parent_id} / ${parent_revision}`],
      [translate('ui.subnet_cidr'), cidr], [translate('ui.availability_zone'), zone || translate('ui.not_specified')]);
  }
  if (op.action === "create-security-group" && op.network_intent) {
    const { name, parent_id, parent_revision } = op.network_intent;
    fields.push([translate('ui.account_geographical'), `${op.account} / ${op.region}`], [translate('ui.security_group_name'), name]);
    if (parent_id) fields.push([translate('ui.parent_network_attributed_version'), `${parent_id} / ${parent_revision}`]);
  }
  if (op.action === "create-elastic-ip" && op.network_intent) {
    const { name, bandwidth_mbps, address_pool } = op.network_intent;
    fields.push([translate('ui.account_geographical'), `${op.account} / ${op.region}`], [translate('ui.internet_ip_name'), name],
      [translate('ui.bandwidth_cap'), `${bandwidth_mbps} Mbps`], [translate('ui.fee_method'), translate('ui.pay_on_flow')]);
    if (address_pool) fields.push([translate('ui.address_pool'), address_pool]);
  }
  if (op.action === "release-elastic-ip" && op.network_intent) {
    const { name, asset_revision, public_address } = op.network_intent;
    fields.push([translate('ui.account_geographical'), `${op.account} / ${op.region}`], [translate('ui.internet_ip_name'), name],
      [translate('ui.address_to_be_released'), public_address], [translate('ui.ownership_revision'), asset_revision]);
  }
  if (["bind-elastic-ip", "unbind-elastic-ip"].includes(op.action) && op.network_intent) {
    const { name, asset_revision, public_address, parent_id, parent_revision, port_id } = op.network_intent;
    fields.push([translate('ui.account_geographical'), `${op.account} / ${op.region}`], [translate('ui.internet_ip_name'), name],
      [translate('ui.internet_address_attribution_version'), `${public_address} / ${asset_revision}`], [translate('ui.instance_attribution_version'), `${parent_id} / ${parent_revision}`]);
    if (port_id) fields.push([translate('ui.netcard_port'), port_id]);
  }
  if (op.network_intent?.rule) {
    const { parent_id, parent_revision, rule } = op.network_intent;
    fields.push([translate('ui.account_geographical'), `${op.account} / ${op.region}`], [translate('ui.security_team_attribution_version'), `${parent_id} / ${parent_revision}`],
      [translate('ui.rule_orientation'), rule.direction === "ingress" ? translate('ui.entry') : translate('ui.step_out')],
      [translate('ui.protocol_port'), `${rule.protocol.toUpperCase()} / ${rule.from_port}–${rule.to_port}`],
      [translate('ui.remote_cidr'), rule.remote_cidr]);
  }
  if (op.action === "revoke-security-group-rule" && op.network_intent) {
    const { parent_id, parent_revision, name } = op.network_intent;
    fields.push([translate('ui.account_geographical'), `${op.account} / ${op.region}`], [translate('ui.security_team_attribution_version'), `${parent_id} / ${parent_revision}`], [translate('ui.rules_to_be_set_aside'), name]);
  }
  return fields;
}
