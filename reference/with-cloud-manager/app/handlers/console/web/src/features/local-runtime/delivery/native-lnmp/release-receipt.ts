import { readNativeLNMPApproval, type NativeLNMPReleaseEvidence } from '../native-lnmp'

type Plan = { manifest?: string; version?: string; sha256: string; baseline_sha256?: string }
type Receipt = { sha256: string; state: string; status: string; native_lnmp_release?: NativeLNMPReleaseEvidence }

export function acceptsReleaseReceipt(plan: Plan, status: string, receipt?: Receipt): boolean {
  const expected = readNativeLNMPApproval(plan.manifest)
  if (!expected) return false
  if (!receipt) return status !== 'succeeded'
  if (receipt.sha256 !== plan.sha256) return false
  const proof = receipt.native_lnmp_release
  if (receipt.state === 'nginx_reload_pending') {
    return !proof && expected.mode === 'reload' && !!expected.require_readiness_evidence &&
      receipt.status === 'uncertain' && ['uncertain', 'approved', 'claimed', 'cancelled', 'abandoned'].includes(status)
  }
  if (!proof) {
    if (receipt.state === 'previous_release_active' || receipt.state === 'install_absent') return false
    if (status === 'succeeded') return !expected.require_readiness_evidence && receipt.state === 'active'
    return receipt.state !== 'rolled_back' || !(expected.require_withdrawal_evidence ||
      expected.require_readiness_evidence && expected.current_version)
  }
  if (receipt.status !== status) return false
  const candidate = proof.version === plan.version && proof.artifact_sha256 === expected.candidate_sha256
  const previous = proof.version === expected.current_version && proof.artifact_sha256 === expected.current_sha256
  const sameRuntime = proof.runtime_sha256 === plan.baseline_sha256
  if (proof.units_withdrawn) {
    return status === 'rejected' && receipt.state === 'install_absent' && !!expected.require_withdrawal_evidence &&
      candidate && sameRuntime && !proof.nginx_revision
  }
  if (expected.mode === 'reload' && (!proof.nginx_revision || !proof.observation_only && !sameRuntime)) return false
  if (status === 'succeeded') return receipt.state === 'active' && candidate
  if (status !== 'rejected' || !previous) return false
  if (receipt.state === 'previous_release_active') {
    return !!expected.require_readiness_evidence && !!proof.observation_only && (expected.mode !== 'reload' || sameRuntime)
  }
  return receipt.state === 'rolled_back' && !proof.observation_only
}
