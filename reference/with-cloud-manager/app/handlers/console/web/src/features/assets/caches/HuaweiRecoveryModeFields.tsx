import { useState } from 'react'
import { translate } from '../../../shared/i18n/runtime'

export function HuaweiRecoveryModeFields() {
  const [mode, setMode] = useState('')
  return <>
    <label>{translate('ui.cache_recovery_destination_mode')}
      <select name="destination_mode" value={mode} onChange={(event) => setMode(event.currentTarget.value)}>
        <option value="">{translate('ui.cache_recovery_huawei_ha')}</option>
        <option value="cluster">{translate('ui.cache_recovery_huawei_cluster')}</option>
        <option value="proxy">{translate('ui.cache_recovery_huawei_proxy')}</option>
      </select>
    </label>
    {mode === 'proxy' && <label><input name="proxy_multi_db" type="checkbox" />{translate('ui.cache_recovery_huawei_multi_db')}</label>}
  </>
}
