package commands

type releaseCronJobSuspensionPair struct {
	Name       string `json:"name"`
	PauseCase  string `json:"pause_case"`
	ResumeCase string `json:"resume_case"`
}

func validReleaseCronJobSuspensionPairs(policy operationReleasePolicy) bool {
	pairs := policy.CronJobSuspensionPairs
	if len(pairs) == 0 {
		return true
	}
	if len(pairs) > len(policy.Cases)/2 {
		return false
	}
	byName := make(map[string]operationReleaseCase, len(policy.Cases))
	for _, c := range policy.Cases {
		byName[c.Name] = c
	}
	names, used := make(map[string]bool, len(pairs)), make(map[string]bool, 2*len(pairs))
	for _, pair := range pairs {
		if !releaseIdentifier(pair.Name) || names[pair.Name] || used[pair.PauseCase] || used[pair.ResumeCase] ||
			!matchingCronJobSuspensionCases(byName[pair.PauseCase], byName[pair.ResumeCase]) {
			return false
		}
		names[pair.Name], used[pair.PauseCase], used[pair.ResumeCase] = true, true, true
	}
	for _, c := range policy.Cases {
		if requiresCronJobSuspensionEvidence(c) && !used[c.Name] {
			return false
		}
	}
	return true
}

func matchingCronJobSuspensionCases(pause, resume operationReleaseCase) bool {
	if !requiresCronJobSuspensionEvidence(pause) || !requiresCronJobSuspensionEvidence(resume) ||
		pause.scope() != resume.scope() || pause.ProviderAPIVersion != resume.ProviderAPIVersion {
		return false
	}
	before, after := pause.CronJobSuspension, resume.CronJobSuspension
	return before.Suspended != nil && *before.Suspended && after.Suspended != nil && !*after.Suspended &&
		before.ClusterID == after.ClusterID && before.UID == after.UID && before.Namespace == after.Namespace && before.Name == after.Name
}

type releaseCronJobResumeResult struct {
	Pair      string `json:"pair"`
	Case      string `json:"case"`
	Operation string `json:"operation_id"`
	Issue     string `json:"issue,omitempty"`
	Passed    bool   `json:"passed"`
}

func verifyReleaseCronJobSuspensionPairs(pairs []releaseCronJobSuspensionPair, cases []operationReleaseResult,
	verified map[string]releaseVerifiedOperation,
) bool {
	if len(pairs) == 0 {
		return true
	}
	byName := make(map[string]int, len(cases))
	for i, c := range cases {
		byName[c.Case.Name] = i
	}
	passed := true
	for _, pair := range pairs {
		pause, resume := &cases[byName[pair.PauseCase]], cases[byName[pair.ResumeCase]]
		issue := cronJobSuspensionPairIssue(*pause, resume, verified[pair.PauseCase], verified[pair.ResumeCase])
		pause.CronJobResume = &releaseCronJobResumeResult{
			Pair: pair.Name, Case: pair.ResumeCase, Operation: resume.Operation, Issue: issue, Passed: issue == "",
		}
		if issue != "" {
			pause.Issues = append(pause.Issues, issue)
			pause.Passed, passed = false, false
		}
	}
	return passed
}

func cronJobSuspensionPairIssue(pause, resume operationReleaseResult, before, after releaseVerifiedOperation) string {
	first, last := pause.CronJobSuspension, resume.CronJobSuspension
	if !pause.Passed || !resume.Passed || first == nil || !first.Passed || first.CheckedAt == nil ||
		first.Observation == nil || last == nil || !last.Passed {
		return "cronjob_resume_cases_unverified"
	}
	if !after.operation.CreatedAt.After(*first.CheckedAt) || after.approvalEvent.Sequence <= before.terminalEvent.Sequence {
		return "cronjob_resume_order_unverified"
	}
	initial, restored := before.operation.CronJobSuspensionIntent, after.operation.CronJobSuspensionIntent
	if initial == nil || restored == nil || initial.Snapshot == restored.Snapshot ||
		initial.CredentialRevision != restored.CredentialRevision || initial.OwnershipRevision != restored.OwnershipRevision {
		return "cronjob_resume_admission_unverified"
	}
	if restored.Generation != first.Observation.Generation {
		return "cronjob_resume_generation_unverified"
	}
	return ""
}
