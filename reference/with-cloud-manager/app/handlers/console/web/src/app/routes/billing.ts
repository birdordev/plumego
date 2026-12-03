import { translate } from '../../shared/i18n/runtime'
import { isAdmin, projectProps } from './project-context'
import { projectPage, type ProjectPageLink } from './project-page'

function reportLink(link: ProjectPageLink) {
  return (params: { account: string; period: string; source: string; revision: string }) =>
    link('billing', new URLSearchParams(params).toString())
}

export const billingRoutes = {
  'billing-summary': projectPage(translate('ui.cost_summary'), () => import('../../features/billing/summary/BillingSummaryPage'),
    (context) => ({
      ...projectProps(context), filters: context.filters, commitFilters: context.commitFilters,
      billLink: reportLink(context.link),
    }), { allowed: isAdmin }),
  'project-allocation': projectPage(translate('ui.project_allocation_title'), () => import('../../features/billing/project-allocation/ProjectAllocationPage'),
    (context) => ({
      ...projectProps(context), filters: context.filters, commitFilters: context.commitFilters, billLink: reportLink(context.link),
    }), { allowed: isAdmin }),
  billing: projectPage(translate('ui.cloud_bill'), () => import('../../features/billing/reports/BillingPage'),
    (context) => ({ ...projectProps(context), filters: context.filters, commitFilters: context.commitFilters }), { allowed: isAdmin }),
  'billing-close': projectPage(translate('ui.billing_close_title'), () => import('../../features/billing/close/ProjectClosePage'),
    (context) => ({ ...projectProps(context), tenant: context.session.profile.tenant, project: context.session.project.id }), { allowed: isAdmin }),
  'billing-budget': projectPage(translate('ui.cloud_budget'), () => import('../../features/billing/budgets/BudgetsPage'), projectProps, { allowed: isAdmin }),
  'project-budget': projectPage(translate('ui.project_budget'), () => import('../../features/billing/project-budget/ProjectBudgetPage'),
    (context) => ({
      ...projectProps(context), filters: context.filters, commitFilters: context.commitFilters, billLink: reportLink(context.link),
    }), { allowed: isAdmin }),
  'billing-allocation': projectPage(translate('ui.cost_allocation'), () => import('../../features/billing/allocation/AllocationPage'),
    projectProps, { allowed: isAdmin }),
}
