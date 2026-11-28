import { translate } from '../i18n/runtime'
import { Component, type ReactNode } from 'react'

export class FeatureBoundary extends Component<{ children: ReactNode; message?: string }, { failed: boolean }> {
  state = { failed: false }

  static getDerivedStateFromError() {
    return { failed: true }
  }

  render() {
    if (this.state.failed) {
      return <p role="alert">{this.props.message ?? translate('ui.detail_view_load_failed')}</p>
    }
    return this.props.children
  }
}
