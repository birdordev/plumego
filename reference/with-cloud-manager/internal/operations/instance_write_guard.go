package operations

func matchesPreparedInstanceWrite(intent, current work) bool {
	if intent.instanceResize != current.instanceResize || intent.resizePreviousRequest != current.resizePreviousRequest ||
		intent.resizeAuditMarker != current.resizeAuditMarker || intent.retirement != current.retirement ||
		intent.retirementScope != current.retirementScope || intent.retirementDiskScope != current.retirementDiskScope {
		return false
	}
	if intent.Action == "create" && (intent.launch.InstanceSpec != current.launch.InstanceSpec ||
		intent.launch.token != current.launch.token || intent.launch.revisions != current.launch.revisions) {
		return false
	}
	if intent.PowerCorrectionIntent == nil || current.PowerCorrectionIntent == nil {
		return intent.PowerCorrectionIntent == current.PowerCorrectionIntent
	}
	return *intent.PowerCorrectionIntent == *current.PowerCorrectionIntent
}
