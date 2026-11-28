import { translate } from '../../shared/i18n/runtime'
import { Suspense } from 'react'
import type { Session } from '../../features/session/store'
import { FeatureBoundary } from '../../shared/components/FeatureBoundary'
import type { ProjectPageLink } from '../routes/project-page'
import { routes, type PageView } from '../routes/registry'

type Props = {
  view: PageView
  session: Session
  filters: string
  commitFilters: (filters: string) => string
  openSelectedBatch: () => void
  link: ProjectPageLink
  expireSession: () => void
}

export function WorkspacePage({ view, ...context }: Props) {
  return <FeatureBoundary key={view} message={translate('ui.could_not_load_the_page_refresh_to_try_again')}>
    <Suspense fallback={<p role="status">{translate('ui.loading_page')}</p>}>
      {routes[view].render(context)}
    </Suspense>
  </FeatureBoundary>
}
