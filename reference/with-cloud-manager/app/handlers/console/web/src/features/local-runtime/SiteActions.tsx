import { useState } from 'react'
import { translate } from '@/shared/i18n/runtime'
import { operationActionLabel } from './delivery/labels'
import { SubmitPlan } from './delivery/SubmitPlan'
import type { LocalOperation } from './delivery/api'
import { clusters, machines, siteTemplate } from './site-templates'

export function SiteActions({ actions, target, saved, ready }: {
  actions: string[]; target: string; saved: (entry: LocalOperation) => void; ready: boolean
}) {
  const [action, choose] = useState(actions[0]!)
  const [name, setName] = useState('')
  const [resource, setResource] = useState('')
  const [commit, setCommit] = useState('')
  const [distro, setDistro] = useState('ubuntu')
  const profile = siteTemplate(action, name, resource, commit, distro)
  const json = JSON.stringify(profile, null, 2)
  return <section className="container-operations-panel">
    <div className="container-operations-switch">
      {actions.map(item => <button key={item} type="button" aria-pressed={action === item}
        onClick={() => { choose(item); setName(''); setResource(''); setCommit('') }}>{operationActionLabel('site-kiri', item)}</button>)}
    </div>
    <p>{clusters.includes(action) ? translate('kiri.cluster') : machines.includes(action) ? translate('kiri.home') :
      action === 'share' ? translate('kiri.public') : translate('kiri.local')}</p>
    <details key={action}><summary>{translate('site.site-templates')}</summary>
      <p>{translate('site.guide')}</p>
      <div className="filters">
        <label>{translate('ui.name')}<input value={name} maxLength={40} placeholder={translate('site.sample')} onChange={e => setName(e.target.value)} /></label>
        {!clusters.includes(action) && <label>{translate('kiri.scope')}<input value={resource} maxLength={128} placeholder={translate('site.sample_target')} onChange={e => setResource(e.target.value)} /></label>}
        {['machine-create', 'machine-lease'].includes(action) && <label>{translate('kiri.distro')}<select value={distro} onChange={e => setDistro(e.target.value)}>
          {['ubuntu','debian','alpine','fedora','arch','rocky','opensuse'].map(v => <option key={v}>{v}</option>)}</select></label>}
        {['share','preview'].includes(action) && <label>{translate('kiri.commit')}<input value={commit} maxLength={40} onChange={e => setCommit(e.target.value)} /></label>}
      </div>
      {profile ? <><pre>{json}</pre>
        <a download={name + '.json'} href={'data:application/json;charset=utf-8,' + encodeURIComponent(json)}>{translate('site.template')}</a>
        <pre>{translate('site.plan', name)}</pre></> : <p>{translate('site.input')}</p>}
    </details>
    {ready ? <SubmitPlan key={action} target={target + '/operations'} saved={saved} kiriAction={action} /> : null}
  </section>
}
