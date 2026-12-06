package cloud

import "with-cloud-manager/internal/identity"

func readOperationEvidenceProfile(profilesPath string, binding identity.CloudAccountBinding) (PublicCloudProfile, bool) {
	var profiles map[string]string
	var profile PublicCloudProfile
	if LoadPrivateProfile(profilesPath, &profiles) != nil ||
		LoadPrivateProfile(profiles[binding.CredentialRef], &profile) != nil ||
		!profile.MatchesCredential(binding.CredentialRef, binding.Revision) || profile.CredentialRevision != binding.Revision ||
		profile.RemoteIdentity(binding.Provider) != binding.RemoteIdentity {
		return PublicCloudProfile{}, false
	}
	return profile, true
}
