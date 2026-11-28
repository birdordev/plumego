import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { DetailFields } from '../../../shared/components/DetailFields'
import { SiteImagePicker } from '../detail/SiteImagePicker'
import { vmStatus } from '../labels'
import type { Image } from '../provisioning/schema'
import { evidenceSchema } from '../schema'
import { member, type Candidate, type Member } from './schema'

export function MemberEditor({ candidate, sitePath, signal, onAdd, back }: {
  candidate: Candidate; sitePath: string; signal: AbortSignal; onAdd: (item: Member) => void; back: () => void
}) {
  const [image, setImage] = useState<Image>()
  const [evidence, setEvidence] = useState('')
  const [verified, setVerified] = useState(false)
  const needsSpace = image && Math.ceil(image.image_size_bytes / 1_048_576) > candidate.disk_mib
  return <form className="catalog-form" onSubmit={(event) => {
    event.preventDefault()
    if (!image || needsSpace) return
    const parsed = member.safeParse({ vm_id: candidate.vm_id, vm_revision: candidate.vm_revision, image_id: image.image_id,
      evidence_sha256: evidence.trim().toLowerCase(), require_verified_backup: verified })
    if (parsed.success) onAdd(parsed.data)
  }}>
    <h3>{translate('ui.fill_out_the_virtual_machine_evacuation_evidence')}</h3>
    <DetailFields fields={[
      [translate('ui.virtual_machine'), candidate.vm_id], [translate('ui.version_5f76b2bf'), candidate.vm_revision], [translate('ui.status'), vmStatus(candidate.state)],
      [translate('ui.network'), candidate.network], [translate('ui.original_ipv4'), candidate.ipv4], [translate('ui.save_disk_mib'), candidate.disk_mib],
    ]} />
    <SiteImagePicker sitePath={sitePath} signal={signal} chosen={image} choose={setImage} />
    {needsSpace && <p role="alert">{translate('ui.images_exceed_the_budget_of_the_virtual_machine_s_disk')}</p>}
    <label>{translate('ui.on_site_evidence_sha_256')}<input value={evidence} onChange={(event) => setEvidence(event.target.value)} autoComplete="off"
        maxLength={64} pattern="[0-9A-Fa-f]{64}" required />
    </label>
    <label><input type="checkbox" checked={verified} onChange={(event) => setVerified(event.target.checked)} />{(' ' + translate('ui.request_a_valid_backup_reply'))}</label>
    <div className="row-actions">
      <button className="primary" disabled={!image || needsSpace || !evidenceSchema.safeParse(evidence.toLowerCase()).success}>{translate('ui.accession_list')}</button>
      <button type="button" onClick={back}>{translate('ui.synchronising_folder_a906fa0d')}</button>
    </div>
  </form>
}
