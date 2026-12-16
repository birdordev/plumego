import { translate } from '@/shared/i18n/runtime'
import type { z } from 'zod'
import type { containerRestartPolicy } from './schema'

export function containerRestartPolicyLabel(policy: z.infer<typeof containerRestartPolicy>) {
  switch (policy.name) {
    case 'on-failure':
      return policy.max_retries
        ? translate('container_lifecycle.restart_limited', policy.max_retries)
        : translate('container_lifecycle.restart_on_failure')
    case 'always': return translate('container_lifecycle.restart_always')
    case 'unless-stopped': return translate('container_lifecycle.restart_unless_stopped')
    case 'no': return translate('container_lifecycle.restart_no')
  }
}
