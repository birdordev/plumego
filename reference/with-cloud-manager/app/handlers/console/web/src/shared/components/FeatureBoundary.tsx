import { translate } from '../i18n/runtime'
import { Component, type ReactNode } from 'react'

export class FeatureBoundary extends Component<{ children: ReactNode; message?: string }, { failed: boolean }> {
  state = { failed: false }

  static getDerivedStateFromError() {
    return { failed: true }
  }

  render() {
    if (this.state.failed) {
      return <p role="alert">{this.props.message ?? translate('ui.could_not_close_temporary_folder_s_b13760f4')}</p>
    }
    return this.props.children
  }
}
