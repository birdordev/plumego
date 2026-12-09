import { translate } from '../i18n/runtime'
import { workspaceHref } from '../navigation/workspace-link'

const views = {
  'pod-monitor': translate('pod.title'),
  'container-monitor': translate('container_monitor.title'),
}

export function MonitoringLinks({ project, current }: { project: string; current: keyof typeof views }) {
  return <nav className="row-actions" aria-label={translate('container_monitor.navigation')}>
    {Object.entries(views).map(([view, label]) => <a key={view} href={workspaceHref(project, view)}
      aria-current={view === current ? 'page' : undefined}>{label}</a>)}
  </nav>
}
