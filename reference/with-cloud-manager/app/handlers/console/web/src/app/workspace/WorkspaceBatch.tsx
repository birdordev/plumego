import { translate } from '../../shared/i18n/runtime'
import { lazy, Suspense, type Ref } from 'react'
import type { BatchEditor } from '../../features/batches/BatchPage'
import { FeatureBoundary } from '../../shared/components/FeatureBoundary'

const BatchPage = lazy(() => import('../../features/batches/BatchPage'))

type Props = {
  base: string
  canExecute: boolean
  active: boolean
  initialInput: string
  editor: Ref<BatchEditor>
}

export function WorkspaceBatch({ base, canExecute, active, initialInput, editor }: Props) {
  return <div hidden={!active}>
    <FeatureBoundary message={translate('ui.could_not_load_a_batch_operation_please_refresh_and_try_again')}>
      <Suspense fallback={active ? <p role="status">{translate('ui.loading_batch_operations')}</p> : null}>
        <BatchPage ref={editor} base={base} canExecute={canExecute} initialInput={initialInput} />
      </Suspense>
    </FeatureBoundary>
  </div>
}
