import { useState, type FormEvent, type ReactNode } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import type { LocalOperation } from './api'
import { PreflightResult } from './PreflightResult'
import { useConnectorPreflight } from './useConnectorPreflight'
import type { defineConnectorPreflight } from './connector-preflight-api'

type Target = { generation: string }
type Labels = {
  title: string
  empty: string
  target: string
  prepare: string
  waiting: string
  ineligible: string
  unavailable: string
}
type Props<T extends Target> = {
  connector: string
  saved: (operation: LocalOperation) => void
  api: ReturnType<typeof defineConnectorPreflight<T>>
  labels: Labels
  option: (target: T) => string
  compare?: (left: T, right: T) => number
  include?: (target: T) => boolean
  fields?: (target: T, disabled: boolean) => ReactNode
  extraInput?: (form: FormData, target: T) => object
}

export function ConnectorPreflightPanel<T extends Target>(props: Props<T>) {
  const [revision, refresh] = useState(0)
  return <section>
    <h3>{props.labels.title}</h3>
    <button type="button" onClick={() => refresh((value) => value + 1)}>{translate('ui.refresh_list')}</button>
    <ConnectorPreflightCatalog key={props.connector + ':' + revision} {...props} />
  </section>
}

function ConnectorPreflightCatalog<T extends Target>(props: Props<T>) {
  const { include } = props
  const result = useResourceRead(props.connector, props.api.targets)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const catalog = include ? Object.fromEntries(Object.entries(result.data).filter(([, target]) => include(target))) : result.data
  if (!Object.keys(catalog).length) return <p role="status">{props.labels.empty}</p>
  return <ConnectorPreflightForm {...props} catalog={catalog} />
}

function ConnectorPreflightForm<T extends Target>({ connector, api, saved, labels, option, compare, catalog, fields, extraInput }: Props<T> & { catalog: Record<string, T> }) {
  const [profile, setProfile] = useState('')
  const flow = useConnectorPreflight(connector, api, saved)
  const { waiting, error, reset } = flow
  const running = flow.running || flow.unconfirmed
  const target = catalog[profile]

  function prepare(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!target) return
    const form = new FormData(event.currentTarget)
    void flow.prepare(() => ({ profile, generation: target.generation, ...extraInput?.(form, target) }))
  }

  return <>
    <form className="filters" onSubmit={prepare}>
      <label>{labels.target}
        <select required value={profile} disabled={running}
          onChange={(event) => { setProfile(event.currentTarget.value); reset() }}>
          <option value="">{translate('ui.please_select_an_item_first')}</option>
          {Object.entries(catalog).sort(([, left], [, right]) =>
            compare ? compare(left, right) : option(left).localeCompare(option(right))).map(([key, item]) =>
            <option key={key} value={key}>{option(item)}</option>)}
        </select>
      </label>
      {target && fields && <div key={profile} onChange={reset}>{fields(target, running || Boolean(waiting))}</div>}
      <button type="submit" disabled={!target || running || waiting && !error}>{
        labels.prepare
      }</button>
    </form>
    <PreflightResult flow={flow} labels={labels} />
  </>
}
