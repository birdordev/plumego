import { z } from 'zod'
import { translate } from '@/shared/i18n/runtime'
import { formText } from '@/shared/detail/form-values'
import { openDetail } from '@/shared/detail/store'
import { OperationForm } from '@/features/operations/forms/OperationForm'
import { projectURL } from '@/features/session/project'
import type { Asset } from '../types'

const port = z.number().int().min(1).max(65535)
const securityRuleSchema = z.strictObject({
  direction: z.enum(['ingress', 'egress']),
  protocol: z.enum(['tcp', 'udp']),
  from_port: port,
  to_port: port,
  remote_cidr: z.union([z.cidrv4(), z.cidrv6()]),
}).refine(({ from_port, to_port }) => from_port <= to_port)

export function showSecurityRuleCreation(asset: Asset) {
  const target = projectURL() + '/network-operations'
  openDetail(translate('ui.request_security_rule_creation'), (stamp) => <>
    <p>{translate('ui.security_rule_approval_note', asset.name || asset.id, asset.account, asset.region)}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submit_a_creation_application')}
      payload={(data) => {
        const rule = securityRuleSchema.safeParse({
          direction: formText(data, 'direction'), protocol: formText(data, 'protocol'),
          from_port: Number(data.get('from_port')), to_port: Number(data.get('to_port')),
          remote_cidr: formText(data, 'remote_cidr').trim(),
        })
        if (!rule.success) throw new Error(translate('ui.invalid_security_rule_input'))
        return { kind: 'security-group-rule', account: asset.account, region: asset.region, parent_id: asset.id, rule: rule.data }
      }}>
      <label>{translate('ui.security_rule_direction')}<select name="direction">
        <option value="ingress">{translate('ui.security_rule_ingress')}</option>
        <option value="egress">{translate('ui.security_rule_egress')}</option>
      </select></label>
      <label>{translate('ui.security_rule_protocol')}<select name="protocol">
        <option value="tcp">{translate('ui.security_rule_tcp')}</option><option value="udp">{translate('ui.security_rule_udp')}</option>
      </select></label>
      <label>{translate('ui.security_rule_from_port')}<input name="from_port" type="number" min={1} max={65535} step={1} required /></label>
      <label>{translate('ui.security_rule_to_port')}<input name="to_port" type="number" min={1} max={65535} step={1} required /></label>
      <label>{translate('ui.remote_cidr')}<input name="remote_cidr" required maxLength={43} placeholder={translate('ui.security_rule_remote_cidr_example')} /></label>
    </OperationForm>
  </>)
}
