package commands

import (
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"with-cloud-manager/app/services/cloud"
	"with-cloud-manager/internal/provider"
	"with-cloud-manager/internal/provider/redfish"
	"with-cloud-manager/internal/provider/vsphere"
)

const fixtureVCenterUUID = "815aa8c1-ddaa-45e4-939c-d06780291947"
const fixtureRedfishUUID = "c750f673-e41b-4dc6-8463-a3eb257322b4"
const fixtureSitePassword = "private-site-password"
const fixtureSessions = "/redfish/v1/SessionService/Sessions"
const fixtureSessionToken = "private-redfish-session"

type sitePreflightFixture struct {
	t                         *testing.T
	failure                   string
	requests, logins, logouts atomic.Int32
	views, destroyed          atomic.Int32
}

func newSitePreflightFixture(t *testing.T, vendor, failure string) (*sitePreflightFixture, cloudPreflightCase, string) {
	t.Helper()
	f := &sitePreflightFixture{t: t, failure: failure}
	handler := f.serveVSphere
	if vendor == provider.Redfish {
		handler = f.serveRedfish
	}
	server := httptest.NewTLSServer(http.HandlerFunc(handler))
	t.Cleanup(server.Close)
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	if failure == "unknown ca" {
		ca = ""
	}
	entry := cloudPreflightCase{Provider: vendor, MinimumObjects: new(2)}
	var config any
	if vendor == provider.Redfish {
		p := cloud.RedfishProfile{Ref: "private-bmc-ref", Config: redfish.Config{
			Endpoint: server.URL, UUID: fixtureRedfishUUID, Site: "lab-bmc", User: "readonly", Password: fixtureSitePassword, CAPEM: ca,
			InventoryChassisHealth:      f.redfishChassisProbe() && !f.redfishTemperatureProbe(),
			InventoryChassisTemperature: f.redfishTemperatureProbe(),
			InventoryMemory:             f.redfishMemoryProbe(),
			InventoryProcessors:         f.redfishProcessorProbe(),
			InventoryStorage:            f.redfishStorageProbe(),
			InventoryNetwork:            f.redfishNetworkProbe(),
			InventoryFirmware:           f.redfishFirmwareProbe(),
		}}
		entry.Name, entry.CredentialRef, entry.ExpectedIdentity = "bmc", p.Ref, p.Identity()
		entry.Region, entry.Kind, entry.MaxRequests = p.Site, provider.BareMetal, 5
		if f.redfishUsesSession() {
			p.AuthMode = "session"
			entry.MaxRequests += 2
		}
		config = p
	} else {
		p := cloud.VSphereProfile{Ref: "private-vmware-ref", Config: vsphere.Config{
			Endpoint: server.URL, VCenterUUID: fixtureVCenterUUID, Username: "readonly", Password: fixtureSitePassword,
			Datacenters: []string{"datacenter-7", "datacenter-9"}, CAPEM: ca,
		}}
		entry.Name, entry.CredentialRef, entry.ExpectedIdentity = "vcenter", p.Ref, p.Identity()
		entry.Region, entry.Kind, entry.MaxRequests = p.Datacenters[0], provider.Instance, 8
		config = p
	}
	body, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "site.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	return f, entry, path
}

func (f *sitePreflightFixture) serveVSphere(w http.ResponseWriter, r *http.Request) {
	f.requests.Add(1)
	var envelope struct {
		Body struct {
			Call struct {
				XMLName  xml.Name
				User     string   `xml:"userName"`
				Password string   `xml:"password"`
				ViewDC   string   `xml:"container"`
				Type     string   `xml:"specSet>propSet>type"`
				Objects  []string `xml:"specSet>objectSet>obj"`
				Token    string   `xml:"token"`
			} `xml:",any"`
		} `xml:"http://schemas.xmlsoap.org/soap/envelope/ Body"`
	}
	if r.Method != http.MethodPost || r.URL.Path != "/sdk" || r.Header.Get("SOAPAction") != `"urn:vim25/7.0"` ||
		xml.NewDecoder(r.Body).Decode(&envelope) != nil || envelope.Body.Call.XMLName.Space != "urn:vim25" {
		f.t.Error("invalid vSphere preflight protocol")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	call := envelope.Body.Call
	method := call.XMLName.Local
	if method != "RetrieveServiceContent" && method != "Login" {
		if cookie, err := r.Cookie("vmware_soap_session"); err != nil || cookie.Value != "private-vcenter-session" {
			f.t.Error("vSphere preflight did not use its own authenticated session")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
	}
	var content string
	switch method {
	case "RetrieveServiceContent":
		identity := fixtureVCenterUUID
		if f.failure == "wrong remote identity" {
			identity = fixtureRedfishUUID
		}
		content = `<returnval><viewManager type="ViewManager">view-manager</viewManager>
			<propertyCollector type="PropertyCollector">collector</propertyCollector>
			<sessionManager type="SessionManager">session-manager</sessionManager>
			<about><apiType>VirtualCenter</apiType><instanceUuid>` + identity + `</instanceUuid></about></returnval>`
	case "Login":
		if call.User != "readonly" || call.Password != fixtureSitePassword {
			f.t.Error("vSphere preflight used the wrong credentials")
		}
		f.logins.Add(1)
		http.SetCookie(w, &http.Cookie{Name: "vmware_soap_session", Value: "private-vcenter-session", Path: "/sdk", Secure: true, HttpOnly: true})
	case "CreateContainerView":
		if call.ViewDC != "datacenter-7" {
			f.t.Error("vSphere opened a view outside the approved datacenter")
		}
		f.views.Add(1)
		content = `<returnval type="ContainerView">private-site-view</returnval>`
	case "RetrievePropertiesEx":
		if call.Type == "Datacenter" {
			if len(call.Objects) != 1 || call.Objects[0] != "datacenter-7" {
				f.t.Error("vSphere read more than the approved datacenter")
			}
			content = `<returnval><objects><obj type="Datacenter">datacenter-7</obj><propSet><name>name</name><val>Lab</val></propSet></objects></returnval>`
		} else {
			content = "<returnval><token>opaque-next</token>" + siteFixtureVM(1) + "</returnval>"
		}
	case "ContinueRetrievePropertiesEx":
		if call.Token != "opaque-next" {
			f.t.Error("vSphere continuation used a different token")
		}
		content = "<returnval>" + siteFixtureVM(2) + "</returnval>"
	case "DestroyView":
		f.destroyed.Add(1)
		if f.failure == "destroy denied" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	case "Logout":
		f.logouts.Add(1)
		if f.failure == "logout denied" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
	default:
		f.t.Error("vSphere preflight called an unexpected method")
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if _, err := fmt.Fprintf(w, `<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><soap:Body><%sResponse xmlns="urn:vim25">%s</%sResponse></soap:Body></soap:Envelope>`,
		method, content, method); err != nil {
		f.t.Error(err)
	}
}

func siteFixtureVM(index int) string {
	return fmt.Sprintf(`<objects><obj type="VirtualMachine">vm-%d</obj>
		<propSet><name>name</name><val>private-vm-%d</val></propSet>
		<propSet><name>config.instanceUuid</name><val>12300000-0000-4000-8000-%012d</val></propSet>
		<propSet><name>config.template</name><val>false</val></propSet>
		<propSet><name>runtime.powerState</name><val>poweredOn</val></propSet></objects>`, index, index, index)
}

func (f *sitePreflightFixture) redfishUsesSession() bool {
	return strings.HasPrefix(f.failure, "session")
}

func (f *sitePreflightFixture) serveRedfish(w http.ResponseWriter, r *http.Request) {
	f.requests.Add(1)
	const systems = "/redfish/v1/Systems"
	root := r.URL.Path == "/redfish/v1/"
	user, password, authenticated := r.BasicAuth()
	if f.redfishUsesSession() {
		if authenticated {
			f.t.Error("Redfish session preflight sent Basic credentials")
		}
		if f.serveRedfishSession(w, r) {
			return
		}
		authenticated = r.Header.Get("X-Auth-Token") == fixtureSessionToken
		if authenticated {
			user, password = "readonly", fixtureSitePassword
		}
	}
	if r.Method != http.MethodGet || root == authenticated || (authenticated && (user != "readonly" || password != fixtureSitePassword)) {
		f.t.Error("unexpected Redfish preflight credentials or method")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	var body string
	switch r.URL.RequestURI() {
	case "/redfish/v1/":
		identity := fixtureRedfishUUID
		if f.failure == "wrong remote identity" {
			identity = fixtureVCenterUUID
		}
		body = `{"UUID":"` + identity + `","Systems":{"@odata.id":"` + systems + `"},"Links":{"Sessions":{"@odata.id":"` + fixtureSessions + `"}}}`
		if f.redfishFirmwareProbe() {
			body = strings.TrimSuffix(body, "}") + fmt.Sprintf(`,"RedfishVersion":%q,"Managers":{"@odata.id":%q}}`,
				fixtureFirmwareProtocol, fixtureFirmwareManagers)
		}
	case systems:
		body = `{"Members@odata.count":2,"Members":[{"@odata.id":"` + systems + `/one"}],"Members@odata.nextLink":"` + systems + `?page=2"}`
	case systems + "?page=2":
		body = `{"Members@odata.count":2,"Members":[{"@odata.id":"` + systems + `/two"}]}`
	case systems + "/one":
		body = `{"@odata.id":"` + r.URL.Path + `","UUID":"` + fixtureRedfishSystemOne + `","Name":"private-node-one","SystemType":"Physical"}`
		if f.redfishChassisProbe() {
			body = withFixtureChassis(body, fixtureRack)
		}
		if f.redfishMemoryProbe() {
			body = withFixtureMemory(body, r.URL.Path)
		}
		if f.redfishProcessorProbe() {
			body = f.withFixtureProcessors(body, r.URL.Path)
		}
		if f.redfishStorageProbe() {
			body = withFixtureStorage(body, r.URL.Path)
		}
		if f.redfishNetworkProbe() {
			body = withFixtureNetwork(body, r.URL.Path)
		}
		if f.redfishFirmwareProbe() {
			body = f.withFixtureFirmware(body, r.URL.Path)
		}
	case systems + "/two":
		body = `{"@odata.id":"` + r.URL.Path + `","UUID":"` + fixtureRedfishSystemTwo + `","Name":"private-node-two","SystemType":"Physical"}`
		if f.redfishChassisProbe() {
			body = withFixtureChassis(body, fixtureSharedRack)
		}
		if f.redfishMemoryProbe() && f.failure != "session memory unreported" {
			body = withFixtureMemory(body, r.URL.Path)
		}
		if f.redfishProcessorProbe() && f.failure != "session processors unreported" {
			body = f.withFixtureProcessors(body, r.URL.Path)
		}
		if f.redfishStorageProbe() && f.failure != "session storage unreported" {
			body = withFixtureStorage(body, r.URL.Path)
		}
		if f.redfishNetworkProbe() && f.failure != "session network unreported" {
			body = withFixtureNetwork(body, r.URL.Path)
		}
		if f.redfishFirmwareProbe() {
			body = f.withFixtureFirmware(body, r.URL.Path)
		}
	default:
		if (f.redfishMemoryProbe() && f.serveRedfishMemory(w, r)) ||
			(f.redfishProcessorProbe() && f.serveRedfishProcessors(w, r)) ||
			(f.redfishStorageProbe() && f.serveRedfishStorage(w, r)) ||
			(f.redfishNetworkProbe() && f.serveRedfishNetwork(w, r)) ||
			(f.redfishFirmwareProbe() && f.serveRedfishFirmware(w, r)) {
			return
		}
		if !f.redfishChassisProbe() || !f.serveRedfishChassis(w, r) {
			f.t.Error("Redfish 预检请求了意外的路径")
			w.WriteHeader(http.StatusNotFound)
		}
		return
	}
	if _, err := io.WriteString(w, body); err != nil {
		f.t.Error(err)
	}
}

func (f *sitePreflightFixture) serveRedfishSession(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case fixtureSessions:
		var login map[string]string
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&login) != nil ||
			login["UserName"] != "readonly" || login["Password"] != fixtureSitePassword {
			f.t.Error("invalid Redfish preflight login")
			w.WriteHeader(http.StatusUnauthorized)
			return true
		}
		f.logins.Add(1)
		w.Header().Set("X-Auth-Token", fixtureSessionToken)
		w.Header().Set("Location", fixtureSessions+"/one")
		w.WriteHeader(http.StatusCreated)
	case fixtureSessions + "/one":
		if r.Method != http.MethodDelete || r.Header.Get("X-Auth-Token") != fixtureSessionToken {
			f.t.Error("invalid Redfish preflight logout")
			w.WriteHeader(http.StatusUnauthorized)
			return true
		}
		f.logouts.Add(1)
		if f.failure == "session logout denied" {
			w.WriteHeader(http.StatusUnauthorized)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		return false
	}
	return true
}
