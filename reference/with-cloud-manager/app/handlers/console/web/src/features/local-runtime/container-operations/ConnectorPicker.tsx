import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { readConnectors } from '../api'

type Props = { onRefresh?: () => void; base: string; connector: string; select: (connector: string) => void }

export function ConnectorPicker(props: Props) {
  const [after, setAfter] = useState('')
  const [revision, refresh] = useState(0)
  const target = props.base + (after ? '?' + new URLSearchParams({ after }) : '')
  return <div className="filters">
    <ConnectorChoices key={target + ':' + revision} {...props} target={target} next={setAfter} />
    {after ? <button type="button" onClick={() => setAfter('')}>{translate('ui.back_to_first_page')}</button> : null}
    <button type="button" onClick={() => { refresh((value) => value + 1); props.onRefresh?.() }}>{translate('ui.refresh_list')}</button>
  </div>
}

function ConnectorChoices({ target, connector, select, next }: Omit<Props, 'base'> & {
  target: string; next: (after: string) => void
}) {
  const result = useResourceRead(target, readConnectors)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { items, next: cursor } = result.data
  return <>
    <label>{translate('container_operations.connector')}
      <select value={connector} onChange={(event) => select(event.currentTarget.value)}>
        <option value="">{translate('ui.please_select_an_item_first')}</option>
        {connector && !items.some(({ id }) => id === connector) ? <option>{connector}</option> : null}
        {items.map(({ id }) => <option key={id}>{id}</option>)}
      </select>
    </label>
    {cursor ? <button type="button" onClick={() => next(cursor)}>{translate('ui.next_page')}</button> : null}
  </>
}
