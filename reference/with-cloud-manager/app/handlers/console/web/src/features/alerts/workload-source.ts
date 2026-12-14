import { translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'

export const workloadSourceRules = {
  kubernetes_pod_source_stale: translate('workload_source.pod_stale'),
  container_source_unhealthy: translate('workload_source.container_unhealthy'),
}

export function workloadSourceRule(rule: string) {
  if (Object.hasOwn(workloadSourceRules, rule)) return workloadSourceRules[rule as keyof typeof workloadSourceRules]
}

export function workloadSourceStatus(rule: string, source: string | undefined) {
  if (workloadSourceRule(rule)) return source === 'unavailable'
    ? translate('workload_source.engine_unavailable') : translate('workload_source.reports_stale')
}

export function workloadSourceLink(project: string, rule: string, subject: string) {
  const [connector, source, namespace] = subject.split('/')
  if (!connector || !source) return undefined
  if (rule === 'kubernetes_pod_source_stale' && namespace) {
    return { title: translate('pod.title'), href: workspaceHref(project, 'pod-monitor',
      new URLSearchParams({ connector, cluster: source, namespace }).toString()) }
  }
  if (rule === 'container_source_unhealthy') {
    return { title: translate('container_monitor.title'), href: workspaceHref(project, 'container-monitor',
      new URLSearchParams({ connector, engine: source }).toString()) }
  }
}
