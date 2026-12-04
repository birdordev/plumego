package commands

import (
	"context"
	"net/http"
	"slices"
	"sync"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/awsec2"
	"with-cloud-manager/internal/provider/openstack"
	"with-cloud-manager/internal/provider/publiccloud"
	"with-cloud-manager/internal/provider/redfish"
	"with-cloud-manager/internal/provider/vsphere"
)

type preflightProfile struct {
	config     cloud.PublicCloudProfile
	aws        cloud.AWSProfile
	openstack  cloud.OpenStackProfile
	vsphere    cloud.VSphereProfile
	redfish    cloud.RedfishProfile
	kubernetes cloud.KubernetesSiteProfile
	issue      string
}

func priorityPreflightProvider(vendor string) bool {
	return vendor == provider.TencentCVM || vendor == provider.AlibabaECS || vendor == provider.HuaweiECS
}

func validPreflightProviderScope(c cloudPreflightCase) bool {
	if c.Kind == provider.Region {
		return false
	}
	switch c.Provider {
	case provider.VSphere:
		return vsphere.SupportsInventory(c.Region, c.Kind)
	case provider.Redfish:
		return redfish.SupportsInventory(c.Region, c.Kind)
	case provider.KubernetesSite:
		return c.Kind == provider.KubernetesCluster
	}
	if c.Kind == provider.BareMetal {
		return false
	}
	if c.Provider == awsec2.Name || c.Provider == openstack.Name {
		switch c.Kind {
		case provider.Instance, provider.Volume, provider.Network, provider.Subnet, provider.SecurityGroup,
			provider.SecurityGroupRule, provider.Image, provider.Zone:
			return true
		default:
			return false
		}
	}
	return preflightProfileEnv(c.Provider) != ""
}

func preflightProfileEnv(vendor string) string {
	switch vendor {
	case provider.TencentCVM:
		_, env := cloud.PublicCloudCommand("verify-tencent")
		return env
	case provider.AlibabaECS:
		_, env := cloud.PublicCloudCommand("verify-alibaba")
		return env
	case provider.HuaweiECS:
		_, env := cloud.PublicCloudCommand("verify-huawei")
		return env
	case awsec2.Name:
		return "CLOUD_MANAGER_AWS_PROFILE"
	case openstack.Name:
		return "CLOUD_MANAGER_OPENSTACK_PROFILE"
	case provider.VSphere:
		return "CLOUD_MANAGER_VSPHERE_PROFILE"
	case provider.Redfish:
		return "CLOUD_MANAGER_REDFISH_PROFILE"
	default:
		return ""
	}
}

func readPreflightProfile(path string, c cloudPreflightCase) preflightProfile {
	var profile preflightProfile
	var target any = &profile.config
	ref := &profile.config.Ref
	switch c.Provider {
	case awsec2.Name:
		target, ref = &profile.aws, &profile.aws.Ref
	case openstack.Name:
		target, ref = &profile.openstack, &profile.openstack.Ref
	case provider.VSphere:
		target, ref = &profile.vsphere, &profile.vsphere.Ref
	case provider.Redfish:
		target, ref = &profile.redfish, &profile.redfish.Ref
	case provider.KubernetesSite:
		target, ref = &profile.kubernetes, &profile.kubernetes.Ref
	}
	if path == "" || cloud.LoadPrivateProfile(path, target) != nil {
		return preflightProfile{issue: "profile_unavailable"}
	}
	if c.CredentialRef != "" && *ref != c.CredentialRef {
		return preflightProfile{issue: "profile_reference_mismatch"}
	}
	return profile
}

func (p preflightProfile) matchesScope(c cloudPreflightCase) bool {
	switch c.Provider {
	case awsec2.Name:
		expected, err := p.aws.RemoteIdentity()
		return err == nil && expected == c.ExpectedIdentity && p.aws.Region == c.Region
	case openstack.Name:
		return p.openstack.Site+":"+p.openstack.Project == c.ExpectedIdentity
	case provider.VSphere:
		return p.vsphere.Identity() == c.ExpectedIdentity && slices.Contains(p.vsphere.Datacenters, c.Region)
	case provider.Redfish:
		return p.redfish.Identity() == c.ExpectedIdentity && p.redfish.Site == c.Region
	case provider.KubernetesSite:
		remote, ok := provider.KubernetesSiteIdentity(p.kubernetes.Site, p.kubernetes.IdentityUID)
		return ok && remote == c.ExpectedIdentity && p.kubernetes.Site == c.Region && c.Kubernetes.matchesNamespaces(p.kubernetes.Namespaces)
	default:
		expected := p.config.AccountID
		if c.Provider == provider.HuaweiECS {
			expected += ":" + p.config.ProjectID
		}
		return expected == c.ExpectedIdentity && (c.Region == provider.DNSGlobalScope || slices.Contains(p.config.Regions, c.Region))
	}
}

func releaseRequiresPreflightProfileRevision(vendor string) bool {
	return vendor == provider.KubernetesSite || vendor == provider.Redfish || priorityPreflightProvider(vendor)
}

func (p preflightProfile) checkedProfileRevision(vendor string) (int64, bool) {
	switch vendor {
	case provider.KubernetesSite:
		return p.kubernetes.CredentialRevision, true
	case provider.Redfish:
		return p.redfish.CredentialRevision, true
	default:
		return p.config.CredentialRevision, priorityPreflightProvider(vendor)
	}
}

type preflightDiscovery interface {
	provider.Discovery
	Identity() string
}

func (p *preflightProfile) connect(ctx context.Context, entry cloudPreflightCase, transport http.RoundTripper, budget *preflightRequestBudget) (preflightDiscovery, func(context.Context) error, error) {
	readBudget := func(ctx context.Context, _ bool) error { return budget.take(ctx) }
	switch entry.Provider {
	case awsec2.Name:
		client, err := awsec2.ConnectWithTransport(ctx, p.aws.Config, budget.transport(transport))
		return client, nil, err
	case openstack.Name:
		client, err := openstack.Connect(ctx, p.openstack.Config, &http.Client{Transport: budget.transport(transport)})
		return client, nil, err
	case provider.VSphere:
		config := p.vsphere.Config
		config.Datacenters = []string{entry.Region}
		client, err := vsphere.ConnectWithRequestBudget(ctx, config, transport, budget.takeVSphere)
		if err != nil {
			return nil, nil, err
		}
		return client, client.CloseVerified, nil
	case provider.Redfish:
		client, err := redfish.ConnectWithRequestBudget(ctx, p.redfish.Config, transport, budget.takeRedfish)
		if err != nil {
			return nil, nil, err
		}
		return client, client.Close, nil
	default:
		client, err := publiccloud.ConnectWithReadBudget(ctx, entry.Provider, p.config.Config, transport, readBudget)
		return client, nil, err
	}
}

// AWS SDK 的凭据加载可能使用独立的请求上下文。
type preflightRequestBudget struct {
	ctx          context.Context
	max          int
	mu           sync.Mutex
	requests     int
	cleanupSlots int
	exhausted    bool
	finished     bool
}

func (b *preflightRequestBudget) take(ctx context.Context) error {
	return b.takeRequest(ctx, 0, false)
}

func (b *preflightRequestBudget) takeVSphere(ctx context.Context, class vsphere.RequestClass) error {
	switch class {
	case vsphere.RequestCleanup:
		return b.takeRequest(ctx, 0, true)
	case vsphere.RequestLogin, vsphere.RequestCreateView:
		return b.takeRequest(ctx, 1, false)
	default:
		return b.take(ctx)
	}
}

func (b *preflightRequestBudget) takeRedfish(ctx context.Context, class redfish.RequestClass) error {
	switch class {
	case redfish.RequestCleanup:
		return b.takeRequest(ctx, 0, true)
	case redfish.RequestLogin:
		return b.takeRequest(ctx, 1, false)
	default:
		return b.take(ctx)
	}
}

func (b *preflightRequestBudget) takeRequest(ctx context.Context, cleanupReserve int, cleanup bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.finished {
		return context.Canceled
	}
	if cleanup {
		if b.cleanupSlots == 0 {
			b.exhausted = true
			return errPreflightBudget
		}
		b.cleanupSlots--
	} else {
		if err := b.ctx.Err(); err != nil {
			return err
		}
		if b.requests+b.cleanupSlots+cleanupReserve >= b.max {
			b.exhausted = true
			return errPreflightBudget
		}
		b.cleanupSlots += cleanupReserve
	}
	b.requests++
	return nil
}

func (b *preflightRequestBudget) finish() (requests int, exhausted bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.finished = true
	return b.requests, b.exhausted
}

func (b *preflightRequestBudget) transport(next http.RoundTripper) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return preflightBudgetTransport{budget: b, next: next}
}

type preflightBudgetTransport struct {
	budget *preflightRequestBudget
	next   http.RoundTripper
}

func (t preflightBudgetTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.budget.take(req.Context()); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	return t.next.RoundTrip(req)
}
