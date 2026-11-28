import { translate } from '../../../shared/i18n/runtime'
import { useCallback, useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { setDetailNotice } from '../../../shared/detail/store'
import { PagedResults } from '../../../shared/collection/PagedResults'
import { vmStatus } from '../labels'
import { listCandidates } from './api'
import { saveDraft } from './draft'
import { MemberEditor } from './MemberEditor'
import { MemberFields } from './MemberFields'
import { maxMembers, type Candidate, type Draft, type Member, type Source } from './schema'

export default function EvacuationEditor({ target, sitePath, source, keyName, signal, stamp, back, review }: {
  target: string; sitePath: string; source: Source; keyName: string; signal: AbortSignal; stamp: number
  back: () => void; review: (draft: Draft) => void
}) {
  const [members, setMembers] = useState<Member[]>([])
  const [editing, setEditing] = useState<Candidate>()
  const [valid, setValid] = useState(true)
  const read = useCallback(async (path: string, after: string, requestSignal: AbortSignal) => {
    const page = await listCandidates(path, after, requestSignal)
    if (page.mode !== source.mode || page.host_revision !== source.host_revision ||
      page.source_fence_generation !== source.source_fence_generation) {
      if (!requestSignal.aborted) setValid(false)
      throw new Error(translate('ui.host_isolation_or_version_changed_please_return_to_the_evacuation'))
    }
    return page
  }, [source])

  function preview() {
    try {
      const draft: Draft = { ...source, id: crypto.randomUUID(), items: members, phase: 'ready' }
      saveDraft(keyName, draft)
      review(draft)
    } catch (error) {
      setDetailNotice(stamp, requestErrorMessage(error), true)
    }
  }

  return <>
    <p>{(translate('ui.host_version_of_source') + ' ')}{source.host_revision}{(' ' + translate('ui.segregation') + ' ')}{source.source_fence_generation}{(' ' + translate('ui.selected') + ' ')}{members.length}/{maxMembers}{(' ' + translate('ui.station'))}</p>
    <section aria-label={translate('ui.selected_evacuees')}>
      {members.map((item, index) => <section key={item.vm_id}>
        <h3>{(translate('ui.members') + ' ')}{index + 1}</h3>
        <MemberFields member={item} />
        {!editing && <button type="button" onClick={() => setMembers((current) => current.filter(({ vm_id }) => vm_id !== item.vm_id))}
          aria-label={(translate('ui.remove') + ' ') + item.vm_id}>{translate('ui.remove')}</button>}
      </section>)}
    </section>
    <div hidden={editing !== undefined}>
      <h3>{translate('ui.candidate_virtual_machine')}</h3>
      <PagedResults target={target} signal={signal} read={read}>{(items) => items.length
        ? <ul className="evacuation-list">{items.map((item) => <li key={item.vm_id}>
          <span>{item.vm_id} · {vmStatus(item.state)} · {item.network}</span>
          <button type="button" disabled={!valid || members.length >= maxMembers || members.some(({ vm_id }) => vm_id === item.vm_id)}
            onClick={() => setEditing(item)} aria-label={(translate('ui.selection') + ' ') + item.vm_id}>{translate('ui.selection')}</button>
        </li>)}</ul> : <p>{translate('ui.there_are_currently_no_options_for_virtual_machines')}</p>}</PagedResults>
    </div>
    {editing ? <MemberEditor key={editing.vm_id} candidate={editing} sitePath={sitePath} signal={signal} back={() => setEditing(undefined)}
      onAdd={(item) => {
        setMembers((current) => [...current, item])
        setEditing(undefined)
      }} />
      : <div className="row-actions">
        <button type="button" className="primary" disabled={!valid || members.length === 0} onClick={preview}>{translate('ui.checking_evacuation_lists')}</button>
        <button type="button" onClick={back}>{translate('ui.return_to_evacuation_desk')}</button>
      </div>}
  </>
}
