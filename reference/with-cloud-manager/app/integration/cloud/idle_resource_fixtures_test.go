package cloudtest

import (
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"with-cloud-manager/internal/identity"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/publiccloud"
)

func idleResourceAdapter(t *testing.T, db *sql.DB, account string, target rolloutPowerTarget) *publiccloud.Client {
	t.Helper()
	auth := &publicCloudCreationFixture{provider: target.provider, region: target.region, account: target.account}
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "sts.tencentcloudapi.com" || r.Host == "sts.aliyuncs.com" || r.Host == "iam.myhuaweicloud.com" {
			auth.serve(t, w, r)
			return
		}
		payload := idleResourceProviderResponse(target, r)
		if payload == "" {
			t.Errorf("unexpected idle resource request: %s %s", r.Host, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, payload); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(remote.Close)
	endpoint, err := url.Parse(remote.URL)
	if err != nil {
		t.Fatal(err)
	}
	profile := publiccloud.Config{Regions: []string{target.region}, AccountID: target.account}
	if target.provider == provider.HuaweiECS {
		profile.ProjectID, profile.IAMToken = fixtureHuaweiProject, fixtureHuaweiIAM
	} else {
		profile.AccessKeyID, profile.AccessKeySecret, profile.SecurityToken = fixtureLaunchKey, fixtureLaunchSecret, fixtureLaunchSession
	}
	client, err := publiccloud.Connect(t.Context(), target.provider, profile, cloudFixtureTransport{endpoint, remote.Client().Transport})
	if err != nil {
		t.Fatal(err)
	}
	accounts := identity.NewStore(db)
	binding, err := accounts.CloudAccountBinding(t.Context(), "tenant", account)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.VerifyCloudAccount(t.Context(), "tenant", account, binding, client.Identity()); err != nil {
		t.Fatal(err)
	}
	return client
}

func idleResourceProviderResponse(target rolloutPowerTarget, r *http.Request) string {
	switch target.provider {
	case provider.TencentCVM:
		body, err := io.ReadAll(r.Body)
		if err != nil || !validFixtureTencentSignature(r, body, fixtureLaunchKey, fixtureLaunchSecret) || r.Header.Get("X-TC-Token") != fixtureLaunchSession {
			return ""
		}
		switch r.Header.Get("X-TC-Action") {
		case "DescribeDisks":
			return `{"Response":{"TotalCount":2,"DiskSet":[
			{"DiskId":"disk-idle","DiskState":"UNATTACHED","DiskUsage":"DATA_DISK","DiskSize":20,"Attached":false},
			{"DiskId":"disk-conflict","DiskState":"UNATTACHED","DiskUsage":"DATA_DISK","DiskSize":20,"Attached":true}]}}`
		case "DescribeAddresses":
			return `{"Response":{"TotalCount":2,"AddressSet":[
			{"AddressId":"eip-idle","AddressStatus":"UNBIND","AddressType":"EIP","AddressIp":"203.0.113.10"},
			{"AddressId":"eip-conflict","AddressStatus":"UNBIND","AddressType":"EIP","AddressIp":"203.0.113.11","NetworkInterfaceId":"eni-fixture"}]}}`
		}
	case provider.AlibabaECS:
		if !validFixtureAlibabaSignature(r, fixtureLaunchKey, fixtureLaunchSecret) || r.Header.Get("X-ACS-Security-Token") != fixtureLaunchSession {
			return ""
		}
		switch r.Header.Get("X-ACS-Action") {
		case "DescribeDisks":
			return fmt.Sprintf(`{"Disks":{"Disk":[
			{"DiskId":"d-idle","Status":"Available","Type":"data","Size":30,"RegionId":%q},
			{"DiskId":"d-conflict","Status":"Available","Type":"data","Size":30,"RegionId":%q,"MountInstances":{"MountInstance":[{"InstanceId":"i-mounted"}]}}]}}`, target.region, target.region)
		case "DescribeEipAddresses":
			return fmt.Sprintf(`{"PageNumber":1,"PageSize":100,"TotalCount":2,"EipAddresses":{"EipAddress":[
			{"AllocationId":"eip-idle","Status":"Available","RegionId":%q,"IpAddress":"203.0.113.10","ServiceManaged":0},
			{"AllocationId":"eip-conflict","Status":"Available","RegionId":%q,"IpAddress":"203.0.113.11","ServiceManaged":0,"VpcId":"vpc-bound"}]}}`, target.region, target.region)
		}
	case provider.HuaweiECS:
		if r.Header.Get("X-Auth-Token") != fixtureHuaweiIAM {
			return ""
		}
		switch r.URL.Path {
		case "/v2/" + fixtureHuaweiProject + "/cloudvolumes/detail":
			return fmt.Sprintf(`{"volumes":[
			{"id":"10000000-0000-4000-8000-000000000001","status":"available","size":40,"bootable":"false","attachments":[],"os-vol-tenant-attr:tenant_id":%q},
			{"id":"10000000-0000-4000-8000-000000000002","status":"available","size":40,"bootable":"false","os-vol-tenant-attr:tenant_id":%q}]}`, fixtureHuaweiProject, fixtureHuaweiProject)
		case "/v3/" + fixtureHuaweiProject + "/eip/publicips":
			return fmt.Sprintf(`{"page_info":{"current_count":2},"publicips":[
			{"id":"20000000-0000-4000-8000-000000000001","status":"DOWN","type":"EIP","public_ip_address":"203.0.113.10","project_id":%q},
			{"id":"20000000-0000-4000-8000-000000000002","status":"DOWN","type":"EIP","public_ip_address":"203.0.113.11","project_id":%q,"associate_instance_id":"bound"}]}`, fixtureHuaweiProject, fixtureHuaweiProject)
		}
	}
	return ""
}
