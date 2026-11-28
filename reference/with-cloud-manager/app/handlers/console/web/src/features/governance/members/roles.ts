import { translate } from '../../../shared/i18n/runtime'
export const roles = { viewer: translate('ui.viewer'), operator: translate('ui.operator'), approver: translate('ui.approver'), admin: translate('ui.administrator') }
export const roleOptions = Object.entries(roles)
