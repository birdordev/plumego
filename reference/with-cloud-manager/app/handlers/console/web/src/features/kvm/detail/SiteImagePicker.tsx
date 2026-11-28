import { translate } from '../../../shared/i18n/runtime'
import { DetailFields } from '../../../shared/components/DetailFields'
import { listImages } from '../provisioning/api'
import type { Image } from '../provisioning/schema'
import { PagedResults } from '../../../shared/collection/PagedResults'

export function SiteImagePicker({ sitePath, signal, chosen, choose }: {
  sitePath: string; signal: AbortSignal; chosen?: Image; choose: (image?: Image) => void
}) {
  if (chosen) return <section aria-label={translate('ui.selected_image')}>
    <DetailFields fields={[
      [translate('ui.image'), chosen.image_id], [translate('ui.size_bytes'), chosen.image_size_bytes], ['SHA-256', chosen.image_sha256],
    ]} />
    <button type="button" onClick={() => choose()}>{translate('ui.change_images')}</button>
  </section>
  return <section aria-label={translate('ui.site_image')}>
    <h3>{translate('ui.select_site_image')}</h3>
    <PagedResults target={sitePath} read={listImages} signal={signal}>{(images) => images.length
      ? <ul className="row-actions">{images.map((image) => <li key={image.image_id}>
        <button type="button" onClick={() => choose(image)}>{image.image_id}</button>
      </li>)}</ul> : <p role="status">{translate('ui.no_images_are_registered_at_this_site')}</p>}</PagedResults>
  </section>
}
