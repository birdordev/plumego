import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { showAlert } from '../detail'
import { alertRules } from '../labels'
import type { AlertDeliveryFailure } from './api'

const dates = new Intl.DateTimeFormat(consoleLocale, { dateStyle: 'medium', timeStyle: 'medium' })
const channels: Record<AlertDeliveryFailure['channel'], string> = {
  webhook: translate('alert_delivery.channel_webhook'),
  smtp: translate('alert_delivery.channel_smtp'),
  wecom: translate('alert_delivery.channel_wecom'),
  feishu: translate('alert_delivery.channel_feishu'),
  dingtalk: translate('alert_delivery.channel_dingtalk'),
  tencent_sms: translate('alert_delivery.channel_tencent_sms'),
}
const reasons: Record<AlertDeliveryFailure['reason'], string> = {
  network_error: translate('alert_delivery.network_error'),
  service_unavailable: translate('alert_delivery.service_unavailable'),
  server_error: translate('alert_delivery.server_error'),
  rate_limited: translate('alert_delivery.rate_limited'),
  timeout: translate('alert_delivery.timeout'),
  receiver_rejected: translate('alert_delivery.receiver_rejected'),
  invalid_destination: translate('alert_delivery.invalid_destination'),
  invalid_http_status: translate('alert_delivery.invalid_http_status'),
  lease_exhausted: translate('alert_delivery.lease_exhausted'),
  invalid_alert_mail: translate('alert_delivery.invalid_alert_mail'),
  smtp_tls_identity: translate('alert_delivery.smtp_tls_identity'),
  smtp_rejected: translate('alert_delivery.smtp_rejected'),
  smtp_unavailable: translate('alert_delivery.smtp_unavailable'),
  sms_unconfirmed: translate('alert_delivery.sms_unconfirmed'),
  unknown: translate('alert_delivery.unknown'),
}
const statuses: Record<AlertDeliveryFailure['delivery_status'], string> = {
  pending: translate('alert_delivery.pending'),
  delivered: translate('alert_delivery.delivered'),
  failed: translate('alert_delivery.failed'),
  unavailable: translate('alert_delivery.unavailable'),
}

export function DeliveryFailureTable({ items, history, busy, onRetry }: {
  items: AlertDeliveryFailure[]
  history: boolean
  busy: boolean
  onRetry: (item: AlertDeliveryFailure) => void
}) {
  const columns = [
    translate('alert_delivery.receiver'), translate('ui.project_alerts'), translate('alert_delivery.failed_at'),
    translate('alert_delivery.failure'), history ? translate('alert_delivery.requeued_at') : translate('ui.actions'),
  ]
  return <ConsoleTable columns={columns} rows={items.map((item) => ({
    key: [item.sink, item.id, item.failed_at].join('/'),
    cells: [
      <><bdi>{item.sink}</bdi><small className="minor">{channels[item.channel]}</small></>,
      <><button type="button" onClick={() => showAlert(item.alert_id)}>{alertRules[item.rule] ?? item.rule}</button>
        <small className="minor">{item.topic === 'project.alert.opened' ? translate('ui.alert_triggered') : translate('ui.alert_resolved')}</small></>,
      <><time dateTime={item.failed_at}>{dates.format(new Date(item.failed_at))}</time><small className="minor"><code>{item.id}</code></small></>,
      <>{reasons[item.reason]}{item.http_status ? <small className="minor">{translate('alert_delivery.http_status', item.http_status)}</small> : null}
        <small className="minor">{translate('alert_delivery.attempts', item.attempts)}</small></>,
      history && item.requeued_at
        ? <><time dateTime={item.requeued_at}>{dates.format(new Date(item.requeued_at))}</time>
          <small className="minor">{item.channel === 'tencent_sms' && item.delivery_status === 'delivered'
            ? translate('alert_delivery.sms_accepted') : statuses[item.delivery_status]}</small></>
        : item.retry_available
          ? <button type="button" disabled={busy} onClick={() => onRetry(item)}>{translate('alert_delivery.retry')}</button>
          : translate('alert_delivery.retry_unavailable'),
    ],
  }))} />
}
