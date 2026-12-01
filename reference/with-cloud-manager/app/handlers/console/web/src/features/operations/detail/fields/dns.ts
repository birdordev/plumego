import { formatNumber, formatSeconds } from '../../../../shared/display/number'
import { translate } from '../../../../shared/i18n/runtime'
import { formatList } from '../../../../shared/display/list'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'
import { dnsRecordTypes } from '../../../assets/dns/schema'

export function dnsOperationFields(operation: OperationDetail): DetailField[] {
  if (operation.dns_record_creation_intent) {
    const { zone_name, name, type, value, ttl, record_id } = operation.dns_record_creation_intent;
    const shownValue = type === dnsRecordTypes.txt ? translate('ui.dns_hidden_value_count', formatNumber(1)) : value
    const fields: DetailField[] = [[translate('ui.trust_area'), zone_name], [translate('ui.parsing_records'), name], [translate('ui.type_value'), type + " / " + shownValue], ["TTL", formatSeconds(ttl)]];
    if (record_id) fields.push([translate('ui.vendor_records_id'), record_id]);
    return fields;
  }
  if (operation.dns_record_deletion_intent) {
    const { zone_name, record } = operation.dns_record_deletion_intent;
    const shownValue = record.type === dnsRecordTypes.txt
      ? translate('ui.dns_hidden_value_count', formatNumber(record.value_count)) : (record.values && formatList(record.values)) ?? '—'
    const fields: DetailField[] = [[translate('ui.trust_area'), zone_name], [translate('ui.to_delete_record_id'), record.name + " / " + record.id],
      [translate('ui.current_status'), translate('ui.disabled_a8c3698b')], [translate('ui.type_value'), record.type + " / " + shownValue],
      ["TTL", formatSeconds(record.ttl)]];
    if (record.line) fields.push([translate('ui.line'), record.line]);
    return fields;
  }
  if (operation.dns_record_update_intent) {
    const { zone_name, record, target_values, target_value_count, target_ttl } = operation.dns_record_update_intent
    const isTXT = record.type === dnsRecordTypes.txt
    const current = isTXT ? translate('ui.dns_hidden_value_count', formatNumber(record.value_count)) : (record.values && formatList(record.values)) ?? '—'
    const target = target_value_count === undefined ? formatList(target_values) : translate('ui.dns_hidden_value_count', formatNumber(target_value_count))
    const fields: DetailField[] = [
      [translate('ui.trust_area'), zone_name], [translate('ui.parsing_record_id'), record.name + ' / ' + record.id], [translate('ui.record_type'), record.type],
      [isTXT ? translate('ui.dns_txt_current') : translate('ui.current_address'), current],
      [isTXT ? translate('ui.dns_txt_target') : translate('ui.destination_address'), target],
      [translate('ui.current_ttl'), formatSeconds(record.ttl)], [translate('ui.target_ttl'), formatSeconds(target_ttl)],
    ]
    if (record.line) fields.push([translate('ui.line'), record.line])
    return fields
  }
  if (operation.dns_record_status_intent) {
    const { zone_name, name, record_id, current_status, enabled } = operation.dns_record_status_intent;
    return [[translate('ui.trust_area'), zone_name], [translate('ui.parsing_record_id'), name + " / " + record_id],
      [translate('ui.parsing_status'), current_status], [translate('ui.target_status'), enabled ? translate('ui.enable_resolution') : translate('ui.disable_parsing')]];
  }
  return [];
}
