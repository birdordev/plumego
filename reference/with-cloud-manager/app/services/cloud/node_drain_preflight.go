package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"time"

	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/operations"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/kubernetes"
)

type nodeDrainReport struct {
	Version            int                       `json:"version"`
	Tenant             string                    `json:"tenant"`
	Project            string                    `json:"project"`
	Account            string                    `json:"account"`
	Region             string                    `json:"region"`
	Cluster            string                    `json:"cluster_id"`
	Snapshot           string                    `json:"snapshot"`
	OwnershipRevision  int64                     `json:"ownership_revision,string"`
	CredentialRevision int64                     `json:"credential_revision,string"`
	CheckedAt          time.Time                 `json:"checked_at"`
	Preview            provider.NodeDrainPreview `json:"preview"`
}

func RunNodeDrainPreflight(parent context.Context, store operations.Store, project identity.Scope, token, profilesPath string,
	input io.Reader, output io.Writer) error {
	const maxInput = 8 << 10
	var request operations.NodeDrainPreviewInput
	body, err := io.ReadAll(io.LimitReader(input, maxInput+1))
	if err != nil || len(body) > maxInput || !models.DecodeUniqueJSONObject(body, &request, true) {
		return errors.New("invalid node drain preflight request")
	}
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	read := func() (operations.NodeDrainPreviewAccess, error) {
		limit, done := context.WithTimeout(ctx, 3*time.Second)
		defer done()
		return store.ReadNodeDrainPreviewAccess(limit, token, project, request)
	}
	before, err := read()
	if err != nil {
		return errors.New("node drain target is invalid, stale, or unauthorized")
	}
	var profiles map[string]string
	if err := LoadPrivateProfile(profilesPath, &profiles); err != nil {
		return errors.New("node drain preflight profile map is unavailable")
	}
	site, err := connectNodeDrainSite(before.Binding, profiles[before.Binding.CredentialRef], request.Region, request.AssetID)
	if err != nil {
		return err
	}
	defer site.CloseIdleConnections()
	site.SetReadBudget(store.NodeDrainPreviewReadGuard(project, token, request, before))
	preview, err := site.PreviewNodeDrain(ctx, request.NodeDrainTarget)
	if err != nil {
		return err
	}
	after, err := read()
	if err != nil || before != after {
		return errors.New("node drain target or authorization changed during preflight")
	}
	return json.NewEncoder(output).Encode(nodeDrainReport{
		Version: 1, Tenant: project.Tenant, Project: project.Project, Account: request.Account, Region: request.Region,
		Cluster: request.AssetID, Snapshot: request.Snapshot, OwnershipRevision: request.OwnershipRevision,
		CredentialRevision: before.Binding.Revision, CheckedAt: time.Now().UTC(), Preview: preview,
	})
}

func connectNodeDrainSite(binding identity.CloudAccountBinding, path, region, cluster string) (*kubernetes.Site, error) {
	site, config, err := loadNodeDrainConfig(binding, path, region, cluster)
	if err != nil {
		return nil, err
	}
	return kubernetes.NewSite(config, site.Site, site.Name)
}

func loadNodeDrainConfig(binding identity.CloudAccountBinding, path, region, cluster string) (KubernetesSiteProfile, kubernetes.Config, error) {
	site, err := loadKubernetesSiteProfile(path)
	if err != nil {
		return KubernetesSiteProfile{}, kubernetes.Config{}, err
	}
	remote, valid := provider.KubernetesSiteIdentity(site.Site, site.IdentityUID)
	readerPath := filepath.Clean(site.NodeDrainReader)
	if !valid || site.Site != region || site.IdentityUID != cluster || !site.matches(binding, remote, false) ||
		!filepath.IsAbs(readerPath) || readerPath == filepath.Clean(site.NodeReader) || readerPath == filepath.Clean(site.NodeWriter) ||
		readerPath == filepath.Clean(site.ScaleWriter) || readerPath == filepath.Clean(site.RestartWriter) ||
		readerPath == filepath.Clean(site.NodeDrainWriter) {
		return KubernetesSiteProfile{}, kubernetes.Config{}, identity.ErrForbidden
	}
	var reader struct {
		SiteNodeProfile
		PortableCSIDrivers []string `json:"portable_csi_drivers,omitempty"`
	}
	if err := LoadPrivateProfile(readerPath, &reader); err != nil {
		return KubernetesSiteProfile{}, kubernetes.Config{}, err
	}
	if reader.CloudIdentity != remote || reader.CredentialRevision != binding.Revision {
		return KubernetesSiteProfile{}, kubernetes.Config{}, identity.ErrForbidden
	}
	config, err := site.WithBearerCredential(reader.Token, reader.TokenFile, reader.ServiceAccount)
	if err != nil {
		return KubernetesSiteProfile{}, kubernetes.Config{}, err
	}
	if !site.IndependentBearerCredential(config) {
		return KubernetesSiteProfile{}, kubernetes.Config{}, identity.ErrForbidden
	}
	config.DrainPortableCSIDrivers = reader.PortableCSIDrivers
	return site, config, nil
}
