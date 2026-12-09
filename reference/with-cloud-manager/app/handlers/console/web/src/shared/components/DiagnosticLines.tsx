import { translate } from '../i18n/runtime'
import { dateText } from '../display/monitoring-values'
import { ConsoleTable } from './ConsoleTable'

const codes = {
  startup: translate('pod.log_startup'), shutdown: translate('pod.log_shutdown'),
  timeout: translate('pod.log_timeout'), connection_refused: translate('pod.log_connection_refused'),
  out_of_memory: translate('pod.log_out_of_memory'), panic: translate('pod.log_panic'),
  health_check: translate('pod.log_health_check'), other: translate('pod.log_other'),
}
const levels = {
  debug: translate('pod.log_debug'), info: translate('pod.log_info'), warn: translate('pod.log_warning'),
  error: translate('pod.log_error'), unknown: translate('ui.unknown'),
}
const states = {
  pending: translate('pod.log_pending'), claimed: translate('pod.log_claimed'),
  ready: translate('pod.log_ready'), unavailable: translate('pod.log_unavailable'),
}

export function DiagnosticLines({ result }: { result: {
  status: keyof typeof states; result?: { at: string; level: keyof typeof levels; code: keyof typeof codes }[]
} }) {
  return <>
    <p role="status">{states[result.status]}</p>
    {result.status === 'ready' ? <ConsoleTable columns={[translate('pod.metric_at'), translate('pod.log_level'), translate('pod.log_code')]}
      rows={(result.result ?? []).map(({ at, level, code }, index) => ({
        key: at + ':' + index, cells: [dateText(at), levels[level], codes[code]],
      }))} /> : null}
  </>
}
