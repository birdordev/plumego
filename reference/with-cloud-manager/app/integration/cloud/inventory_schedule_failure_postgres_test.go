package cloudtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/commands"
	"with-cloud-manager/internal/controller"
	"with-cloud-manager/internal/provider"
)

func TestAcceptanceInventoryScheduleFailureReason(t *testing.T) {
	db, app, _ := setupAccountInventory(t)
	root := accountSourcePath + "/tc/inventory-schedules"
	verifyModeFixture(t, db, "tc")
	scheduleResponse(t, app, "POST", root, inventoryAdminToken, "", `{"region":"ap-test","kind":"instance","interval_seconds":600,"enabled":true}`, 201)
	readSchedule := func(outcome, reason string) {
		t.Helper()
		page := accountPageData[controller.Schedule](t, scheduleResponse(t, app, "GET", root, inventoryAdminToken, "", "", 200))
		if len(page.Items) != 1 || page.Items[0].LastOutcome != outcome || page.Items[0].LastFailureReason != reason {
			t.Fatalf("schedule outcome=%q reason=%q, got %+v", outcome, reason, page.Items)
		}
	}
	run := func(execute controller.Execute, outcome, reason string) {
		t.Helper()
		pitrExec(t, db, `UPDATE cmp_inventory_schedules SET next_at=clock_timestamp() WHERE account_id='tc'`)
		stop, wait := runManagedSchedule(t, db, execute)
		defer func() { stop(); wait() }()
		pitrWait(t, outcome+" schedule settlement", func(ctx context.Context) (bool, error) {
			var finished bool
			err := db.QueryRowContext(ctx, `SELECT last_outcome=$1 AND COALESCE(last_failure_reason,'')=$2
				AND next_at>clock_timestamp() AND lease_until IS NULL
				FROM cmp_inventory_schedules WHERE account_id='tc'`, outcome, reason).Scan(&finished)
			return finished, err
		})
		readSchedule(outcome, reason)
	}
	readSchedule("", "")
	run(func(ctx context.Context, task controller.Task) (controller.Publish, error) {
		return nil, scanManagedFixture(ctx, db, task, func(context.Context, string) (provider.Page, error) {
			return provider.Page{Next: "same"}, nil
		})
	}, "failure", "cursor_loop")
	scheduleResponse(t, app, "GET", root, inventoryViewerToken, "", "", 403)
	server := httptest.NewTLSServer(app)
	t.Cleanup(server.Close)
	var output bytes.Buffer
	args := []string{"schedules", "tenant", "source", "tc"}
	if err := commands.RunCloudAccountsClient(t.Context(), args, server.URL, inventoryAdminToken, nil, &output, server.Client().Transport); err != nil ||
		!strings.Contains(output.String(), `"last_failure_reason":"cursor_loop"`) {
		t.Fatalf("schedule failure CLI: %v %s", err, output.String())
	}
	// Simulate a legacy controller finishing a later failure without writing the new fields.
	pitrExec(t, db, `UPDATE cmp_inventory_schedules SET last_finished_at=last_finished_at+interval '1 second' WHERE account_id='tc'`)
	readSchedule("failure", "")
	const privateDetails = "private fixture details"
	run(func(context.Context, controller.Task) (controller.Publish, error) {
		return nil, errors.New(privateDetails)
	}, "failure", "execution_failed")
	response := scheduleResponse(t, app, "GET", root, inventoryAdminToken, "", "", 200)
	if strings.Contains(response.Body.String(), privateDetails) {
		t.Fatal("execution error details leaked through the schedule API")
	}
	run(func(context.Context, controller.Task) (controller.Publish, error) {
		return nil, nil
	}, "success", "")
	response = scheduleResponse(t, app, "GET", root, inventoryAdminToken, "", "", 200)
	if strings.Contains(response.Body.String(), "last_failure_reason") {
		t.Fatal("successful settlement returned a failure reason")
	}
	fixture := scheduleResponse(t, app, "GET", "/openapi.json", inventoryAdminToken, "", "", 200)
	var document openapi.Document
	if err := json.Unmarshal(fixture.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	const scheduleRoute = "/v1/tenants/{tenant}/projects/{project}/cloud-accounts/{account}/inventory-schedules"
	collection := document.Paths[scheduleRoute]
	for _, entry := range []struct {
		operation *openapi.Operation
		status    string
		list      bool
	}{
		{collection.Get, "200", true},
		{collection.Post, "201", false},
		{document.Paths[scheduleRoute+"/{schedule}"].Patch, "200", false},
	} {
		if entry.operation == nil {
			t.Fatal("OpenAPI is missing an inventory schedule operation")
		}
		data := entry.operation.Responses[entry.status].Content["application/json"].Schema.Properties["data"]
		if entry.list {
			items := data.Properties["items"].Items
			if items == nil {
				t.Fatal("OpenAPI is missing inventory schedule items")
			}
			data = *items
		}
		if data.Properties["last_failure_reason"].Type != "string" {
			t.Fatalf("OpenAPI operation %s is missing the schedule failure field", entry.operation.OperationID)
		}
	}
}
