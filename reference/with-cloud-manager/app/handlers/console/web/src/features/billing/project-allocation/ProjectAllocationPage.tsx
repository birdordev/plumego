import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { translate } from '../../../shared/i18n/runtime'
import type { BillingReportLink } from '../report-link'
import { ProjectAllocationFilters } from './ProjectAllocationFilters'
import { ProjectAllocationResults } from './ProjectAllocationResults'
import { readProjectAllocation, validAllocationFilters } from './api'

type Props = { base: string; filters: string; commitFilters: (input: string) => string; billLink: BillingReportLink }

export default function ProjectAllocationPage(props: Props) {
  return <ProjectAllocation key={JSON.stringify([props.base, props.filters])} {...props} />
}

function ProjectAllocation({ base, filters, commitFilters, billLink }: Props) {
  const [attempt, setAttempt] = useState(0)
  const [invalid, setInvalid] = useState(false)
  const valid = validAllocationFilters(new URLSearchParams(filters))
  const refresh = () => setAttempt((count) => count + 1)

  function apply(next: string) {
    if (next && !validAllocationFilters(new URLSearchParams(next))) {
      setInvalid(true)
      return
    }
    setInvalid(false)
    if (commitFilters(next) === filters) refresh()
  }

  return <div className="collection-page">
    <ProjectAllocationFilters filters={filters} apply={apply} />
    {(invalid || (filters && !valid)) && <p role="alert">{translate('ui.project_allocation_invalid_filters')}</p>}
    {valid && <>
      <div className="row-actions"><button type="button" onClick={refresh}>{translate('ui.refresh_summary')}</button></div>
      <AllocationPageContent key={attempt} base={base} filters={filters} billLink={billLink} />
    </>}
  </div>
}

function AllocationPageContent({ base, filters, billLink }: Pick<Props, 'base' | 'filters' | 'billLink'>) {
  const [accountPages, setAccountPages] = useState([''])
  const [centerPages, setCenterPages] = useState([''])
  const query = new URLSearchParams(filters)
  const accountAfter = accountPages.at(-1)
  const centerAfter = centerPages.at(-1)
  if (accountAfter) query.set('after_account', accountAfter)
  if (centerAfter) query.set('after_center', centerAfter)
  const target = base + '/billing/allocation-summary?' + query.toString()
  return <AllocationRead key={target} target={target} billLink={billLink}
    accounts={{ pages: accountPages, update: setAccountPages }}
    centers={{ pages: centerPages, update: setCenterPages }} />
}

function AllocationRead({ target, billLink, accounts, centers }: {
  target: string; billLink: BillingReportLink; accounts: PageActionsProps; centers: PageActionsProps
}) {
  const result = useResourceRead(target, readProjectAllocation)
  if (result.state === 'loading') return <p role="status">{translate('ui.reading_fees_summary')}</p>
  if (result.state !== 'ready') return <p role="alert">{requestErrorMessage(result.error)}</p>
  return <ProjectAllocationResults summary={result.data} billLink={billLink}
    accountPages={<PageActions {...accounts} next={result.data.next_account} />}
    centerPages={<PageActions {...centers} next={result.data.next_center} />} />
}

type PageActionsProps = { pages: string[]; next?: string; update: (pages: string[]) => void }

function PageActions({ pages, next, update }: PageActionsProps) {
  const previous = pages.length > 1
  if (!previous && !next) return null
  return <div className="row-actions">
    {previous && <button type="button" onClick={() => update(pages.slice(0, -1))}>{translate('ui.previous_page')}</button>}
    {next && <button type="button" onClick={() => update([...pages, next])}>{translate('ui.next_page')}</button>}
  </div>
}
