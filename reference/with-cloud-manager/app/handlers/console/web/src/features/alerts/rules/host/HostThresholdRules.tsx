import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { detailMetrics, metrics, readHostDetailRules, readHostRules, type HostRule } from './api'
import { HostRuleForm } from './HostRuleForm'
import { HostPressureRules } from './HostPressureRules'
import { basicHostThresholdDefinition } from './labels'

type RuleListProps = { target: string; resource: string; onSaved: () => void }

export function HostThresholdRules({ target, resource, onSaved, details, pressure }: RuleListProps & { details: boolean; pressure: boolean }) {
  const [generation, reload] = useState(0)
  return <section>
    <h4>{resource}</h4>
    <p>{translate('host_threshold.evidence')}</p>
    <button type="button" onClick={() => reload((value) => value + 1)}>{translate('traffic.rule_reload')}</button>
    <HostRuleList key={generation} target={target} resource={resource} onSaved={onSaved} detailed={false} />
    {details ? <HostRuleList key={'detail-' + generation} target={target} resource={resource} onSaved={onSaved} detailed /> : null}
    {pressure ? <HostPressureRules key={'pressure-' + generation} target={target} resource={resource} onSaved={onSaved} /> : null}
  </section>
}

function HostRuleList({ target, resource, onSaved, detailed }: RuleListProps & { detailed: boolean }) {
  const state = useResourceRead<{ items: HostRule[] }>(target, detailed ? readHostDetailRules : readHostRules)
  if (state.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (state.state === 'error') return <p role="alert">{requestErrorMessage(state.error)}</p>
  return <div>
    {detailed && <p>{translate('host_threshold.restart_evidence')}</p>}
    {(detailed ? detailMetrics : metrics).map((metric) => <HostRuleForm key={metric} target={target} resource={resource} metric={metric}
      definition={basicHostThresholdDefinition(metric)}
      existing={state.data.items.find((item) => item.metric === metric)} onSaved={onSaved} />)}
  </div>
}
