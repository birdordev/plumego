import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { readHostPressureRules, type HostRule } from './api'
import { HostRuleForm } from './HostRuleForm'
import { pressureThresholdMetrics } from './labels'

export function HostPressureRules(props: { target: string; resource: string; onSaved: () => void }) {
  return <details>
    <summary>{translate('host_threshold.pressure')}</summary>
    <PressureRuleEditor {...props} />
  </details>
}

function PressureRuleEditor({ target, resource, onSaved }: { target: string; resource: string; onSaved: () => void }) {
  const state = useResourceRead(target, readHostPressureRules)
  const [selected, select] = useState('')
  const [saved, save] = useState<Partial<Record<HostRule['metric'], HostRule>>>({})
  if (state.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (state.state === 'error') return <p role="alert">{requestErrorMessage(state.error)}</p>
  const definition = pressureThresholdMetrics.find((option) => option.metric === selected)
    ?? pressureThresholdMetrics.find((option) => option.metric === state.data.items[0]?.metric)
    ?? pressureThresholdMetrics[0]
  return <>
    <label>{translate('host.metric')} <select value={definition.metric} onChange={(event) => select(event.target.value)}>
      {pressureThresholdMetrics.map(({ metric, name }) => <option value={metric} key={metric}>{name}</option>)}
    </select></label>
    <HostRuleForm key={definition.metric} target={target} resource={resource} metric={definition.metric}
      definition={definition} existing={saved[definition.metric] ?? state.data.items.find((item) => item.metric === definition.metric)}
      onSaved={(rule) => { save((previous) => ({ ...previous, [rule.metric]: rule })); onSaved() }} />
  </>
}
