package commands

import (
	"fmt"
	"net/http"
	"strings"
)

func (f *sitePreflightFixture) redfishProcessorProbe() bool {
	return strings.HasPrefix(f.failure, "session processors")
}

func (f *sitePreflightFixture) withFixtureProcessors(system, path string) string {
	body := strings.TrimSuffix(system, "}") + fmt.Sprintf(`,"Processors":{"@odata.id":%q}`, path+"/Processors")
	if f.failure == "session processors without summary count" {
		return body + "}"
	}
	count := 1
	if f.failure == "session processors summary mismatch" && strings.HasSuffix(path, "/two") {
		count = 2
	}
	return body + fmt.Sprintf(`,"ProcessorSummary":{"Count":%d}}`, count)
}

func (f *sitePreflightFixture) serveRedfishProcessors(w http.ResponseWriter, r *http.Request) bool {
	const first = "/redfish/v1/Systems/one/Processors"
	const second = "/redfish/v1/Systems/two/Processors"
	var body string
	switch path := r.URL.Path; path {
	case first, second:
		body = fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#ProcessorCollection.ProcessorCollection","Members@odata.count":1,"Members":[{"@odata.id":%q}]}`, path, path+"/cpu")
		if f.failure == "session processors gpu" && path == second {
			body = fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#ProcessorCollection.ProcessorCollection","Members@odata.count":2,
				"Members":[{"@odata.id":%q},{"@odata.id":%q}]}`, path, path+"/cpu", path+"/gpu")
		}
	case first + "/cpu", second + "/cpu":
		processorType, health := "CPU", "OK"
		socket := "private CPU socket"
		if path == second+"/cpu" {
			health = "Warning"
			switch f.failure {
			case "session processors critical":
				health = "Critical"
			case "session processors missing socket":
				socket = ""
			case "session processors unknown health":
				health = ""
			case "session processors unknown type":
				processorType = ""
			}
		}
		body = fixtureProcessorPreflightMember(path, processorType, health, socket)
	case second + "/gpu":
		body = fixtureProcessorPreflightMember(path, "GPU", "Critical", "GPU 1")
	default:
		return false
	}
	if _, err := fmt.Fprint(w, body); err != nil {
		f.t.Error(err)
	}
	return true
}

func fixtureProcessorPreflightMember(path, processorType, health, socket string) string {
	return fmt.Sprintf(`{"@odata.id":%q,"@odata.type":"#Processor.v1_21_0.Processor","ProcessorType":%q,"Socket":%q,
		"Status":{"State":"Enabled","Health":%q},"SerialNumber":"private-processor-serial"}`, path, processorType, socket, health)
}
