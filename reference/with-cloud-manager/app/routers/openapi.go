package routers

import (
	"maps"
	"net/http"

	"github.com/birdordev/plumego/core"
	plumelog "github.com/birdordev/plumego/log"
	"github.com/birdordev/plumego/x/openapi"

	"with-cloud-manager/app/handlers/accounts"
	"with-cloud-manager/app/handlers/assets"
	billinghttp "with-cloud-manager/app/handlers/billing"
	consolehttp "with-cloud-manager/app/handlers/console"
	"with-cloud-manager/app/handlers/governance"
	operationhttp "with-cloud-manager/app/handlers/operations"
	"with-cloud-manager/app/handlers/transport"
	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/app/models"
)

func registerOpenAPI(app *core.App, console *consolehttp.ConsoleConfig) error {
	consoleEnabled := console != nil
	var encoded []byte
	if err := app.Get("/openapi.json", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write(encoded); err != nil {
			app.Logger().Warn("OpenAPI response write failed", plumelog.Fields{})
		}
	})); err != nil {
		return err
	}
	schemes := map[string]openapi.SecurityScheme{"serviceBearer": {Type: "http", Scheme: "bearer"}}
	readAuth := []openapi.SecurityRequirement{{"serviceBearer": {}}}
	writeAuth := readAuth
	if consoleEnabled {
		schemes["consoleSession"] = openapi.SecurityScheme{Type: "apiKey", In: "cookie", Name: consolehttp.ConsoleCookie}
		schemes["consoleCSRF"] = openapi.SecurityScheme{Type: "apiKey", In: "header", Name: consolehttp.ConsoleCSRFHeader}
		readAuth = []openapi.SecurityRequirement{{"serviceBearer": {}}, {"consoleSession": {}}}
		writeAuth = []openapi.SecurityRequirement{{"serviceBearer": {}}, {"consoleSession": {}, "consoleCSRF": {}}}
	}
	generator := openapi.New().WithComponents(&openapi.Components{SecuritySchemes: schemes})
	list, history, export, topology := assets.InventoryReadOpenAPI(readAuth)
	lbListener := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "name": openapi.String, "protocol": openapi.String,
		"port": openapi.Integer, "end_port": openapi.Integer,
		"target_group_ids": {Type: "array", Items: &openapi.String},
		"tls": {Type: "object", Properties: map[string]openapi.Schema{
			"security_policy":               openapi.String,
			"security_policy_editable":      {Type: "boolean"},
			"server_certificate_configured": {Type: "boolean"},
			"client_ca_configured":          {Type: "boolean"},
			"mutual_authentication":         {Type: "boolean"},
		}},
	}}
	lbTargetGroup := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "name": openapi.String, "kind": openapi.String, "protocol": openapi.String, "algorithm": openapi.String, "exclusive": {Type: "boolean"},
	}}
	lbBackendMember := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"key": openapi.String, "group_id": openapi.String, "port": openapi.Integer, "weight": openapi.Integer, "role": openapi.String, "weight_editable": {Type: "boolean"},
	}}
	lbBackendCheck := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"key": openapi.String, "listener_id": openapi.String, "group_id": openapi.String, "rule_id": openapi.String,
		"port": openapi.Integer, "listener_port": openapi.Integer, "status": openapi.String,
	}}
	lbData := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"tencent_tls_config_id": openapi.String,
		"observed_at":           {Type: "string", Format: "date-time"},
		"listeners":             {Type: "array", Items: &lbListener}, "target_groups": {Type: "array", Items: &lbTargetGroup},
		"backends": {Type: "object", Properties: map[string]openapi.Schema{
			"members": {Type: "array", Items: &lbBackendMember}, "checks": {Type: "array", Items: &lbBackendCheck},
		}},
	}}
	lbConfiguration := openapi.Op{
		OperationID: "readProjectLoadBalancerConfiguration", Security: readAuth,
		Summary: "Read the latest complete snapshot of load balancer listeners and backend groups",
		Params: []openapi.Param{
			{Name: "account", In: "query", Required: true, Schema: openapi.String},
			{Name: "region", In: "query", Required: true, Schema: openapi.String},
		},
		Responses: map[string]openapi.Response{
			"200": {Description: "Latest complete configuration snapshot. backends are provided only when backend inventory is enabled at collection time and include backend members with their actually reported health results. key is used only for association within the current snapshot.", Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{"data": lbData}}},
			}},
			"400": {Description: "Invalid query parameter"}, "401": {Description: "Invalid service credential"},
			"403": {Description: "Project not accessible"}, "404": {Description: "Not refreshed, parent instance not visible, or the snapshot is no longer valid"},
			"503": {Description: "Asset store unavailable"},
		},
	}
	dnsRecord := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"id": openapi.String, "name": openapi.String, "type": openapi.String, "ttl": openapi.Integer,
		"status": openapi.String, "line": openapi.String, "value_count": openapi.Integer,
		"txt_manageable": {Type: "boolean"},
		"values":         {Type: "array", Items: &openapi.String},
	}}
	dnsRecords := openapi.Op{
		OperationID: "readProjectDNSZoneRecords", Security: readAuth,
		Summary: "Page through the latest complete record-set snapshot of a public DNS hosted zone",
		Params: []openapi.Param{
			{Name: "account", In: "query", Required: true, Schema: openapi.String},
			{Name: "offset", In: "query", Description: "Zero-based row offset", Schema: openapi.Integer},
			{Name: "limit", In: "query", Description: "1 to 100 records per page, default 50", Schema: openapi.Integer},
		},
		Responses: map[string]openapi.Response{
			"200": {Description: "A page of the latest complete snapshot. TXT values are represented by their count and optional txt_manageable capability.", Content: map[string]openapi.MediaType{
				"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
					"data": {Type: "object", Properties: map[string]openapi.Schema{
						"observed_at": {Type: "string", Format: "date-time"}, "records": {Type: "array", Items: &dnsRecord},
						"total": openapi.Integer, "next_offset": openapi.Integer,
					}},
				}}},
			}},
			"400": {Description: "Invalid query parameter"}, "401": {Description: "Invalid service credential"},
			"403": {Description: "Project not accessible"}, "404": {Description: "Not refreshed, parent asset not visible, or the snapshot is no longer valid"},
			"503": {Description: "Asset store unavailable"},
		},
	}
	accountOp := func(id, status, description string, mutation bool) openapi.Op {
		auth := readAuth
		responses := map[string]openapi.Response{
			status: {Description: description}, "401": {Description: "Invalid service credential"},
			"403": {Description: "Account or project not accessible"}, "503": {Description: "Store unavailable"},
		}
		if mutation {
			auth = writeAuth
			responses["400"] = openapi.Response{Description: "Invalid parameter"}
			responses["409"] = openapi.Response{Description: "Account or state conflict"}
			responses["413"] = openapi.Response{Description: "Request body too large"}
			responses["415"] = openapi.Response{Description: "Unsupported media type"}
		}
		return openapi.Op{OperationID: id, Security: auth, Responses: responses}
	}
	bucketSetting := func(id, description string) openapi.Op {
		op := accountOp(id, "200", description, false)
		op.Params = []openapi.Param{{Name: "account", In: "query", Required: true, Schema: openapi.String}}
		op.Responses["200"] = openapi.Response{Description: description,
			Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
				"data": {Type: "object", Properties: map[string]openapi.Schema{"state": openapi.String, "observed_at": {Type: "string", Format: "date-time"}}},
			}}}}}
		op.Responses["400"] = openapi.Response{Description: "Invalid object bucket identifier or account parameter"}
		op.Responses["404"] = openapi.Response{Description: "Object bucket not visible or without valid observation"}
		return op
	}
	receiptOp := func(id, description string) openapi.Op {
		return describeOperationReceipt(accountOp(id, "202", description, true))
	}
	patchAccount := accountOp("changeCloudAccount", "200", "Changed account", true)
	patchAccount.Body = &openapi.RequestBody{
		Required:    true,
		Description: "Account actions include rotate, suspend, resume, share, unshare, transfer. Generic cloud accounts that have completed identity verification support enable-write and disable-write. Redfish uses the separate enable-bare-metal-power and disable-bare-metal-power.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object", Properties: map[string]openapi.Schema{
				"action": openapi.String, "credential_ref": openapi.String, "target_project": openapi.String,
			},
		}}},
	}
	patchAccount.Responses["409"] = openapi.Response{Description: "Current account state or vendor does not allow the action, including an unsettled Redfish account transfer"}
	patchAccount.Responses["412"] = openapi.Response{Description: "Current account ETag required"}
	patchAccount.Params = []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}}
	ownership := accountOp("transferAssetOwnership", "200", "Confirmed project ownership of the resource", true)
	ownership.Responses["409"] = openapi.Response{Description: "Resource state blocks transfer, including missing current shutdown evidence or required bare-metal clearance"}
	ownership.Responses["412"] = openapi.Response{Description: "Current resource ownership revision required"}
	ownership.Params = patchAccount.Params
	ownership.Body = &openapi.RequestBody{Required: true, Description: "Submit account, region, kind, asset_id, and target_project. A pending assignment may be confirmed in its current project. Transfers require management rights in both projects.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "kind": openapi.String, "asset_id": openapi.String, "target_project": openapi.String,
		}}}}}
	submit := receiptOp("submitInstanceOperation", "Durably accepted instance operation")
	submit.Responses["412"] = openapi.Response{Description: "Current resource revision required"}
	submit.Responses["429"] = openapi.Response{Description: "Project pending-operation quota is exhausted"}
	submit.Params = []openapi.Param{
		{Name: "If-Match", In: "header", Required: true, Schema: openapi.String},
		{Name: "Idempotency-Key", In: "header", Required: true, Schema: openapi.String},
	}
	submit.Body = &openapi.RequestBody{Required: true, Description: "Supports start, stop, reboot, delete, attach-volume and detach-volume. Volume actions require volume_id and volume_revision. AWS attach requires device. Detach requires guest_unmounted=true, and delete and detach both require independent approval.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "action": openapi.String,
				"volume_id": openapi.String, "volume_revision": openapi.Integer, "device": openapi.String, "guest_unmounted": {Type: "boolean"}}}}}}
	retire := receiptOp("retireTencentInstance", "Tencent Cloud CVM, Alibaba Cloud ECS or Huawei Cloud ECS retirement registered; releases the instance and its system volume and requires independent approval")
	retire.Params = submit.Params
	retire.Responses["412"] = openapi.Response{Description: "Current instance ownership revision and inventoried system volume required"}
	retire.Responses["429"] = submit.Responses["429"]
	retire.Body = &openapi.RequestBody{Required: true, Description: "account, region, asset_id, system_disk_id and confirm_asset_id are required. The confirmation value must exactly match the instance ID.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String,
			"system_disk_id": openapi.String, "confirm_asset_id": openapi.String,
		}}}}}
	create := receiptOp("createInstance", "Creation intent and quota reservation durably accepted")
	create.Responses["429"] = openapi.Response{Description: "Active operation or managed instance quota is exhausted"}
	create.Params = []openapi.Param{{Name: "Idempotency-Key", In: "header", Required: true, Schema: openapi.String}}
	createFields := map[string]openapi.Schema{}
	for _, field := range []string{"account", "region", "name", "image_id", "size", "network_id", "security_group_id"} {
		createFields[field] = openapi.String
	}
	create.Body = &openapi.RequestBody{Required: true, Description: "Creates an instance in an AWS, OpenStack, Tencent Cloud, Alibaba Cloud or Huawei Cloud account with writes enabled. network_id uses the subnet ID for AWS, Tencent Cloud or Huawei Cloud, the vSwitch ID for Alibaba Cloud, or the Neutron network UUID for OpenStack. size uses the corresponding vendor flavor identifier.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: createFields}}}}
	review := accountOp("resolveInstanceOperation", "200", "Independent approver decision recorded", true)
	review.Body = &openapi.RequestBody{Required: true, Description: "Submit decision, evidence_ref and, when applicable, provider_request_id. Reviewing an instance deletion requires current access to the asset and its account. Volume attach and detach, and Alibaba Cloud instance deletion with a preserved disk set, require observation to confirm success.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"decision": openapi.String, "evidence_ref": openapi.String, "provider_request_id": openapi.String,
		}}}}}
	retryObservation := accountOp("retryInstanceCreationObservation", "200", "Read-only observation of the recovered operation", true)
	retryObservation.Responses["412"] = openapi.Response{Description: "The re-observation authorization changed while processing"}
	retryObservation.Body = &openapi.RequestBody{Required: true, Description: "An independent approver submits evidence_ref. repair_queue repairs only supported operations that were dispatched and have a queue anomaly, reusing the original operation ID. Volume attach and detach recheck both assets and require an authoritative relationship readback. OpenStack and Huawei Cloud instance deletion require the original vendor receipt. AWS instance deletion requires an exact terminated state. Alibaba Cloud instance deletion requires the disk set recorded before dispatch and can resume without a receipt. Tencent Cloud retirement can resume after dispatch without a receipt, using the original instance and system disk. Alibaba Cloud public DNS creation requires provider_resource_id when the receipt is lost.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"evidence_ref": openapi.String, "provider_resource_id": openapi.String, "repair_queue": {Type: "boolean"},
		}}}}}
	approval := accountOp("decideInstanceApproval", "200", "Pre-send approval decision recorded", true)
	approval.Responses["412"] = openapi.Response{Description: "The resource or authorization revision underlying the request is no longer valid"}
	approval.Responses["409"] = openapi.Response{Description: "Approval decision conflicts, its deadline expired, the deployment is unverified or expired, the instance is deletion-protected, or the external ticket approval is invalid"}
	approval.Body = &openapi.RequestBody{Required: true, Description: "Submit approve or reject. Approving a power-on operation linked to a deployment requires the verified deployment_id.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"decision": openapi.String, "deployment_id": openapi.String,
		}}}}}
	preview := accountOp("previewInstanceDeletion", "200", "Local instance deletion impact preview including ownership revision, protection state, known volume link count, approval requirements and vendor support status", false)
	preview.Responses["400"] = openapi.Response{Description: "Invalid instance coordinates"}
	for _, name := range []string{"account", "region", "asset_id"} {
		preview.Params = append(preview.Params, openapi.Param{Name: name, In: "query", Required: true, Schema: openapi.String})
	}
	retirementPreview := accountOp("previewTencentInstanceRetirement", "200", "Ownership revision of currently stopped instances across the three preferred clouds and inventoried disk IDs pending vendor verification", true)
	retirementPreview.Params = preview.Params
	events := accountOp("listInstanceOperationEvents", "200", "Ordered project operation events from the PostgreSQL primary with a continuation cursor and optional verified_after_fingerprint. Applying events may include dispatch_worker_revision. Eligible power transitions include power_evidence. HPA, source bucket replication, and bucket retention preflight rejections by clean Worker builds include preflight_evidence with the rejection reason and worker_revision.", false)
	events.Responses["503"] = openapi.Response{Description: "Operation ledger unavailable or connected to a PostgreSQL standby"}
	events.Responses["400"] = openapi.Response{Description: "Invalid event cursor or page size"}
	events.Responses["409"] = openapi.Response{Description: "The requested cursor is ahead of available history or its event fingerprint changed"}
	events.Params = []openapi.Param{{Name: "after", In: "query", Schema: openapi.String}, {Name: "limit", In: "query", Schema: openapi.Integer},
		{Name: "after_fingerprint", In: "query", Schema: openapi.String, Description: "Fingerprint of the previous page's event at the nonzero after sequence."}}
	network := receiptOp("createNetworkResource", "Durably accepted network resource creation intent, including elastic IP allocation")
	network.Responses["412"] = openapi.Response{Description: "Parent network or parent security group requires the current ownership revision"}
	network.Responses["429"] = submit.Responses["429"]
	network.Params = []openapi.Param{create.Params[0], {Name: "If-Match", In: "header", Schema: openapi.String}}
	rule := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"direction": openapi.String, "protocol": openapi.String, "from_port": openapi.Integer, "to_port": openapi.Integer, "remote_cidr": openapi.String,
	}}
	network.Body = &openapi.RequestBody{Required: true, Description: "account, region and kind are required. Network, subnet and group creation requires name. AWS, Tencent Cloud, Alibaba Cloud and Huawei Cloud create IPv4 VPCs with cidr. Subnets require parent_id, cidr and If-Match. Tencent Cloud and Alibaba Cloud subnets also require zone; Huawei Cloud subnets may omit zone. AWS and Alibaba Cloud security groups require the parent VPC's parent_id and If-Match. security-group-rule requires a TCP or UDP rule, the parent security group parent_id and If-Match. Tencent Cloud, Alibaba Cloud and Huawei Cloud accept IPv4 or IPv6 CIDR. AWS and OpenStack accept IPv4 CIDR. elastic-ip requires name and bandwidth_mbps, and Huawei Cloud additionally requires address_pool. Rule creation and elastic IP allocation always require independent approval.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{"account": openapi.String, "region": openapi.String, "kind": openapi.String,
				"name": openapi.String, "parent_id": openapi.String, "cidr": openapi.String, "zone": openapi.String, "rule": rule,
				"bandwidth_mbps": openapi.Integer, "address_pool": openapi.String}}}}}
	snapshot := receiptOp("createVolumeSnapshot", "Durably accepted Tencent Cloud, Alibaba Cloud or Huawei Cloud snapshot request requiring independent approval")
	snapshot.Params = submit.Params
	snapshot.Responses["412"] = openapi.Response{Description: "Missing the current source volume ownership revision, or the source volume ownership revision changed"}
	snapshot.Responses["429"] = submit.Responses["429"]
	snapshot.Body = &openapi.RequestBody{Required: true,
		Description: "account, region, volume_id and name are required. If-Match uses the source volume ownership revision. allow_attached defaults to false. Set it to true to allow a crash-consistent snapshot while the volume is attached.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{"account": openapi.String, "region": openapi.String, "volume_id": openapi.String,
				"name": openapi.String, "allow_attached": {Type: "boolean"}}}}}}
	deleteSnapshot := receiptOp("deleteVolumeSnapshot", "Durably accepted volume snapshot deletion request requiring independent approval")
	deleteSnapshot.Params = submit.Params
	deleteSnapshot.Responses["412"], deleteSnapshot.Responses["429"] = snapshot.Responses["412"], submit.Responses["429"]
	deleteSnapshot.Body = &openapi.RequestBody{Required: true,
		Description: "account, region, asset_id and volume_id are required. If-Match uses the source volume ownership revision. Independent approval and vendor evidence are required after acceptance.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "volume_id": openapi.String,
		}}}}}
	restore := receiptOp("restoreVolumeFromSnapshot", "Durably accepted new data volume restore request requiring independent approval")
	restore.Params = submit.Params
	restore.Responses["412"], restore.Responses["429"] = snapshot.Responses["412"], submit.Responses["429"]
	restore.Body = &openapi.RequestBody{Required: true,
		Description: "account, region, asset_id (snapshot), volume_id (source volume), name, zone, disk_type and size_gib are required. If-Match uses the source volume ownership revision. encrypted must match the source snapshot's encryption state.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "volume_id": openapi.String,
			"name": openapi.String, "zone": openapi.String, "disk_type": openapi.String, "size_gib": openapi.Integer, "encrypted": {Type: "boolean"},
		}}}}}
	rollback := receiptOp("rollbackVolumeToSnapshot", "Durably accepted original volume rollback request requiring independent approval")
	rollback.Params = submit.Params
	rollback.Responses["412"], rollback.Responses["429"] = snapshot.Responses["412"], submit.Responses["429"]
	rollback.Body = &openapi.RequestBody{Required: true,
		Description: "account, region, asset_id (source snapshot), volume_id (original volume) and confirm_overwrite=true are required. If-Match uses the source volume ownership revision. Rollback overwrites writes on the original volume made after the snapshot.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "volume_id": openapi.String, "confirm_overwrite": {Type: "boolean"},
		}}}}}
	imageCreation := receiptOp("createSystemImage", "Durably accepted system volume image request requiring independent approval")
	imageCreation.Params = submit.Params
	imageCreation.Responses["412"] = openapi.Response{Description: "Current source instance ownership revision required"}
	imageCreation.Responses["429"] = submit.Responses["429"]
	imageCreation.Body = &openapi.RequestBody{Required: true, Description: "Submit account, region, instance_id and name. If-Match uses the source instance ownership revision. The source instance must be stopped, and an Alibaba Cloud source instance must have only the system volume attached.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "instance_id": openapi.String, "name": openapi.String,
		}}}}}
	imageCopy := receiptOp("copyPrivateImage", "Durably accepted cross-region image copy request requiring independent approval")
	imageCopy.Params = submit.Params
	imageCopy.Responses["412"] = openapi.Response{Description: "Current source image ownership revision required"}
	imageCopy.Responses["429"] = submit.Responses["429"]
	imageCopy.Body = &openapi.RequestBody{Required: true, Description: "Submit source account, region and asset_id plus target destination_region, name and destination_account. Tencent Cloud and Alibaba Cloud may omit destination_account. Huawei Cloud must specify another IAM project account under the same enterprise account that belongs to the current platform project.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "name": openapi.String,
			"destination_account": openapi.String, "destination_region": openapi.String,
		}}}}}
	imageDeletion := receiptOp("deleteOwnedImage", "Durably accepted owned image deletion request requiring independent approval")
	imageDeletion.Params = submit.Params
	imageDeletion.Responses["412"] = openapi.Response{Description: "Latest image ownership revision and valid account inventory required"}
	imageDeletion.Responses["429"] = submit.Responses["429"]
	imageDeletion.Body = &openapi.RequestBody{Required: true, Description: "Submit account, region and asset_id. If-Match uses the image ownership revision. Instances using the image, pending requests or enabled catalog templates block deletion.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String,
		}}}}}
	deleteNetwork := receiptOp("deleteNetworkResource", "Durably accepted VPC, subnet or security group deletion request requiring independent approval")
	deleteNetwork.Params = submit.Params
	deleteNetwork.Responses["412"] = openapi.Response{Description: "Valid ownership and inventory of the current asset and its parents required"}
	deleteNetwork.Responses["429"] = submit.Responses["429"]
	dnsRecordCreation := receiptOp("createDNSRecord", "Durably accepted public DNS record creation request requiring independent approval")
	dnsRecordCreation.Params = submit.Params
	dnsRecordCreation.Responses["412"] = openapi.Response{Description: "Current hosted zone ownership revision and record snapshot required"}
	dnsRecordCreation.Responses["429"] = submit.Responses["429"]
	dnsRecordCreation.Body = &openapi.RequestBody{Required: true,
		Description: "account, asset_id, observed_at, name, type, value and ttl are required. name is within the hosted zone. Supported types are A, AAAA, CNAME, MX, TXT and CAA. CAA uses flags, tag and property. MX uses priority mail.example.com. TXT accepts one plain, unquoted ASCII value up to 255 bytes. If-Match uses the hosted zone ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "asset_id": openapi.String, "observed_at": {Type: "string", Format: "date-time"},
			"name": openapi.String, "type": openapi.String, "value": openapi.String, "ttl": openapi.Integer,
		}}}}}
	dnsRecordDeletion := receiptOp("deleteDNSRecord", "Durably accepted deletion request for a disabled public DNS record, requiring independent approval")
	dnsRecordDeletion.Params = submit.Params
	dnsRecordDeletion.Responses["412"] = openapi.Response{Description: "Current hosted zone ownership revision and record snapshot required"}
	dnsRecordDeletion.Responses["429"] = submit.Responses["429"]
	dnsRecordDeletion.Body = &openapi.RequestBody{Required: true,
		Description: "account, asset_id, record_id and observed_at are required. The target must be a disabled A, AAAA, CNAME, MX, TXT or CAA record with supported values. If-Match uses the hosted zone ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object",
			Properties: map[string]openapi.Schema{
				"account": openapi.String, "asset_id": openapi.String, "record_id": openapi.String, "observed_at": {Type: "string", Format: "date-time"},
			},
		}}}}
	workloadScale, workloadRestart := kubernetesMutationHints(receiptOp, submit)
	cronJobSuspension := cronJobSuspensionHint(receiptOp, submit)

	dnsRecordUpdate := receiptOp("updateDNSRecord", "Public DNS value and TTL modification accepted, requiring independent approval")
	dnsRecordUpdate.Params = submit.Params
	dnsRecordUpdate.Responses["412"] = openapi.Response{Description: "Current hosted zone ownership revision and record snapshot required"}
	dnsRecordUpdate.Responses["429"] = submit.Responses["429"]
	dnsRecordUpdate.Body = &openapi.RequestBody{Required: true,
		Description: "account, asset_id, record_id, observed_at, values and ttl are required. The target is an enabled public A, AAAA, CNAME, MX, TXT or CAA record. For CAA, set type to CAA and submit the full value set. CNAME requires one target. MX uses priority mail.example.com. For TXT, explicitly set type to TXT and submit unquoted ASCII values up to 255 bytes each. Omit type for other record types.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object", Properties: map[string]openapi.Schema{
				"account": openapi.String, "asset_id": openapi.String, "record_id": openapi.String,
				"observed_at": {Type: "string", Format: "date-time"},
				"type":        openapi.String,
				"values":      {Type: "array", Items: &openapi.Schema{Type: "string"}}, "ttl": openapi.Integer,
			},
		}}},
	}
	dnsRecordStatus := receiptOp("setDNSRecordStatus", "Durably accepted public DNS enable or disable resolution request requiring independent approval")
	dnsRecordStatus.Params = submit.Params
	dnsRecordStatus.Responses["412"] = openapi.Response{Description: "Current hosted zone ownership revision and record snapshot required"}
	dnsRecordStatus.Responses["429"] = submit.Responses["429"]
	dnsRecordStatus.Body = &openapi.RequestBody{Required: true,
		Description: "account, asset_id, record_id, observed_at and enabled are required. Supports A, AAAA, CNAME, MX, TXT and CAA records with supported values. If-Match uses the hosted zone ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object",
			Properties: map[string]openapi.Schema{
				"account": openapi.String, "asset_id": openapi.String, "record_id": openapi.String,
				"observed_at": {Type: "string", Format: "date-time"}, "enabled": {Type: "boolean"},
			},
		}}}}
	volumeCreate := receiptOp("createVolume", "Durably accepted standalone pay-as-you-go data volume creation request requiring independent approval")
	volumeCreate.Params = create.Params
	volumeCreate.Responses["412"] = openapi.Response{Description: "The specified zone lacks a valid inventory for the current credential generation"}
	volumeCreate.Responses["429"] = submit.Responses["429"]
	volumeCreate.Body = &openapi.RequestBody{Required: true,
		Description: "account, region, zone, name, disk_type and size_gib are required. encrypted=true requires confirmation of encryption. Only a single exclusive unattached pay-as-you-go data volume is supported.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object",
			Properties: map[string]openapi.Schema{
				"account": openapi.String, "region": openapi.String, "zone": openapi.String, "name": openapi.String,
				"disk_type": openapi.String, "size_gib": openapi.Integer, "encrypted": {Type: "boolean"},
			},
		}}}}
	volumeReleasePreview := accountOp("previewVolumeRelease", "200", "Local dependency preview including volume capacity, ownership revision, snapshots and active operations", false)
	volumeReleasePreview.Responses["409"] = openapi.Response{Description: "The volume management mode prevents platform release"}
	volumeReleasePreview.Responses["400"] = openapi.Response{Description: "Invalid query parameter"}
	volumeReleasePreview.Responses["412"] = openapi.Response{Description: "Valid inventory for the current credential generation required"}
	volumeReleasePreview.Params = []openapi.Param{
		{Name: "account", In: "query", Required: true, Schema: openapi.String},
		{Name: "region", In: "query", Required: true, Schema: openapi.String},
		{Name: "asset_id", In: "query", Required: true, Schema: openapi.String},
	}
	volumeRelease := receiptOp("releaseVolume", "Durably accepted standalone pay-as-you-go data volume release request requiring independent approval")
	volumeRelease.Params = submit.Params
	volumeRelease.Responses["412"] = openapi.Response{Description: "Current volume capacity, ownership revision and valid inventory required"}
	volumeRelease.Responses["429"] = submit.Responses["429"]
	volumeRelease.Body = &openapi.RequestBody{Required: true,
		Description: "account, region, asset_id, size_gib and confirm_asset_id are required. The confirmation ID must equal asset_id. If-Match uses the volume ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object",
			Properties: map[string]openapi.Schema{
				"account": openapi.String, "region": openapi.String, "asset_id": openapi.String,
				"size_gib": openapi.Integer, "confirm_asset_id": openapi.String,
			},
		}}}}
	resizeOptions := accountOp("readInstanceResizeOptions", "200", "Local candidate flavors for the current instance, returning pending, ready or unavailable", false)
	refreshResizeOptions := accountOp("refreshInstanceResizeOptions", "202", "Requests the controller to collect candidate flavors for the instance", true)
	delete(refreshResizeOptions.Responses, "409")
	delete(refreshResizeOptions.Responses, "415")
	resizeOptionsBody := map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
		Type: "object", Properties: map[string]openapi.Schema{"data": {Type: "object", Properties: map[string]openapi.Schema{
			"state": openapi.String, "current_type": openapi.String, "ownership_revision": openapi.Integer,
			"zone": openapi.String, "target_types": {Type: "array", Items: &openapi.Schema{Type: "string"}},
			"observed_at": {Type: "string", Format: "date-time"}, "expires_at": {Type: "string", Format: "date-time"},
		}}},
	}}}
	resizeOptions.Responses["200"] = openapi.Response{Description: "Local candidate flavors for the current instance, returning pending, ready or unavailable", Content: resizeOptionsBody}
	refreshResizeOptions.Responses["202"] = openapi.Response{Description: "Collection registered, or an existing candidate-flavor snapshot reused", Content: resizeOptionsBody}
	for _, op := range []*openapi.Op{&resizeOptions, &refreshResizeOptions} {
		op.Responses["400"] = openapi.Response{Description: "Invalid scope parameter or vendor not supported"}
		op.Responses["412"] = openapi.Response{Description: "Instance flavor inventory for the current credential generation required"}
		for _, name := range []string{"account", "region", "asset_id"} {
			op.Params = append(op.Params, openapi.Param{Name: name, In: "query", Required: true, Schema: openapi.String})
		}
	}
	bucketEncryptionEnable := receiptOp("enableBucketEncryption", "Object bucket default AES256 encryption request accepted and awaiting independent approval")
	bucketEncryptionEnable.Params = submit.Params
	bucketEncryptionEnable.Responses["412"] = openapi.Response{Description: "Current bucket ownership revision and an observation of unconfigured default encryption required"}
	bucketEncryptionEnable.Responses["429"] = submit.Responses["429"]
	bucketEncryptionEnable.Body = &openapi.RequestBody{
		Required: true, Description: "account and asset_id. asset_id includes the bucket name and creation time; the target is fixed to vendor-managed AES256.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object", Properties: map[string]openapi.Schema{
				"account": openapi.String, "asset_id": openapi.String,
			},
		}}},
	}
	bucketVersioningChange := receiptOp("setBucketVersioning", "Object bucket versioning change accepted and awaiting independent approval")
	bucketVersioningChange.Params = submit.Params
	bucketVersioningChange.Responses["412"] = openapi.Response{Description: "Current bucket ownership revision and a confirmed versioning state required"}
	bucketVersioningChange.Responses["429"] = submit.Responses["429"]
	bucketVersioningChange.Body = &openapi.RequestBody{
		Required: true, Description: "account, asset_id, current_state and target_state. asset_id includes the bucket name and creation time.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object", Properties: map[string]openapi.Schema{
				"account": openapi.String, "asset_id": openapi.String, "current_state": openapi.String, "target_state": openapi.String,
			},
		}}},
	}
	instanceResize := receiptOp("resizeInstance", "Durably accepted instance flavor change request requiring independent approval")
	powerCorrection := receiptOp("requestInstancePowerCorrection", "Durably accepted power correction request requiring independent approval and pre-dispatch evidence.")
	powerCorrection.Params = submit.Params
	powerCorrection.Responses["412"] = openapi.Response{Description: "The instance ownership, expectation or observed drift evidence changed."}
	powerCorrection.Responses["429"] = submit.Responses["429"]
	powerCorrection.Body = &openapi.RequestBody{Required: true,
		Description: "Supply all six fields from the instance and confirmed drift report. If-Match uses the instance ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object",
			Properties: map[string]openapi.Schema{
				"account": openapi.String, "region": openapi.String, "asset_id": openapi.String,
				"desired_revision": openapi.String, "desired_state": openapi.String, "observed_at": {Type: "string", Format: "date-time"},
			},
		}}}}
	instanceResize.Params = submit.Params
	instanceResize.Responses["412"] = openapi.Response{Description: "Current instance flavor, ownership revision and valid inventory required"}
	instanceResize.Responses["429"] = submit.Responses["429"]
	instanceResize.Body = &openapi.RequestBody{Required: true,
		Description: "account, region, asset_id, current_type and target_type are required. Tencent Cloud requires accept_auto_start=true, and the vendor will start the instance. If-Match uses the instance ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object",
			Properties: map[string]openapi.Schema{
				"account": openapi.String, "region": openapi.String, "asset_id": openapi.String,
				"current_type": openapi.String, "target_type": openapi.String, "accept_auto_start": {Type: "boolean"},
			},
		}}}}
	volumeResize := receiptOp("resizeVolume", "Durably accepted pay-as-you-go data volume expansion request requiring independent approval")
	volumeResize.Params = submit.Params
	volumeResize.Responses["412"] = openapi.Response{Description: "Current volume capacity, ownership revision and valid inventory required"}
	volumeResize.Responses["429"] = submit.Responses["429"]
	volumeResize.Body = &openapi.RequestBody{Required: true,
		Description: "Only Tencent Cloud, Alibaba Cloud and Huawei Cloud exclusive unattached pay-as-you-go data volumes are supported. account, region, asset_id, current_gib and target_gib are required. If-Match uses the volume ownership revision, and the target capacity must exceed the current capacity.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object",
			Properties: map[string]openapi.Schema{
				"account": openapi.String, "region": openapi.String, "asset_id": openapi.String,
				"current_gib": {Type: "integer"}, "target_gib": {Type: "integer"},
			},
		}}}}
	databaseRename := receiptOp("renameDatabaseInstance", "Durably accepted managed database instance rename request requiring independent approval")
	databaseRename.Params = submit.Params
	databaseRename.Responses["412"] = openapi.Response{Description: "Current database name, ownership revision and valid inventory required"}
	databaseRename.Responses["429"] = submit.Responses["429"]
	databaseRename.Body = &openapi.RequestBody{Required: true,
		Description: "account, region, asset_id, current_name and name are required. Updates the instance display name. If-Match uses the database instance ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object",
			Properties: map[string]openapi.Schema{
				"account": openapi.String, "region": openapi.String, "asset_id": openapi.String,
				"current_name": openapi.String, "name": openapi.String,
			},
		}}}}
	bareMetalPower := receiptOp("requestBareMetalPower", "Durably accepted bare metal power operation requiring independent approval")
	bareMetalPower.Params = submit.Params
	bareMetalPower.Responses["412"] = openapi.Response{Description: "Current asset ownership revision and valid inventory required"}
	bareMetalPower.Responses["429"] = submit.Responses["429"]
	bareMetalPower.Body = transport.ServiceCatalogBody([]string{"account", "region", "asset_id", "action"}, false)
	bareMetalPower.Body.Description = "Bare metal system UUID, site and account, plus power-on-bare-metal or shutdown-bare-metal. An optional deployment binds an approved PXE stage and installation to a new boot request atomically."
	bareMetalPower.Body.Content["application/json"].Schema.Properties["deployment"] = openapi.Schema{
		Type: "object",
		Properties: map[string]openapi.Schema{
			"stage_operation": openapi.String, "installer_id": openapi.String, "image_sha256": openapi.String,
		},
	}
	bareMetalPXE := receiptOp("requestBareMetalPXE", "Durably accepted one-time bare metal PXE boot request requiring independent approval")
	bareMetalPXE.Params = submit.Params
	bareMetalPXE.Responses["412"] = bareMetalPower.Responses["412"]
	bareMetalPXE.Responses["429"] = submit.Responses["429"]
	bareMetalPXE.Body = transport.ServiceCatalogBody([]string{"account", "region", "asset_id", "action"}, false)
	bareMetalPXE.Body.Description = "Bare metal system UUID, site and account, plus stage-bare-metal-pxe or cancel-bare-metal-pxe."
	cacheBackup := receiptOp("createCacheBackup", "Durably accept an independently approved Tencent Redis, Alibaba Tair, or Huawei DCS manual backup request")
	cacheRecovery := receiptOp("recoverCacheInstance", "Request independently approved cache recovery into an isolated destination")
	cacheRecovery.Params = submit.Params
	cacheRecovery.Responses["412"] = openapi.Response{Description: "Current source ownership and approved destination inventory required"}
	cacheRecovery.Responses["429"] = submit.Responses["429"]
	cacheRecovery.Body = cacheRecoveryRequestBody()
	cacheRename := receiptOp("renameCacheInstance", "Durably accepted managed cache instance rename request requiring independent approval")
	cacheRename.Params = submit.Params
	cacheRename.Responses["412"] = openapi.Response{Description: "Current cache name, ownership revision and valid inventory required"}
	cacheRename.Responses["429"] = submit.Responses["429"]
	cacheRename.Body = &openapi.RequestBody{Required: true,
		Description: "account, region, asset_id, current_name and name are required. The new name is 4-60 characters, starts with a letter, and may contain letters, digits, underscores and hyphens. If-Match uses the ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{
			Type: "object",
			Properties: map[string]openapi.Schema{
				"account": openapi.String, "region": openapi.String, "asset_id": openapi.String,
				"current_name": openapi.String, "name": openapi.String,
			},
		}}}}
	balancerRename := receiptOp("renameLoadBalancer", "Durably accepted load balancer rename request requiring independent approval")
	balancerRename.Params = submit.Params
	balancerRename.Responses["412"] = openapi.Response{Description: "Current resource name, ownership revision and valid inventory required"}
	balancerRename.Responses["429"] = submit.Responses["429"]
	balancerRename.Body = &openapi.RequestBody{Required: true,
		Description: "Submit account, region, asset_id, current_name and name. If-Match uses the load balancer ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String,
			"name": openapi.String, "current_name": openapi.String,
		}}}}}
	listenerRename := receiptOp("renameLoadBalancerListener", "Durably accepted load balancer listener rename request requiring independent approval")
	listenerRename.Params = submit.Params
	listenerRename.Responses["412"] = openapi.Response{Description: "Listener current name, parent instance ownership revision and current configuration snapshot required"}
	listenerRename.Responses["429"] = submit.Responses["429"]
	listenerRename.Body = &openapi.RequestBody{Required: true,
		Description: "account, region, asset_id, listener_id, current_name and name are required. asset_id and If-Match use the parent load balancer's ID and ownership revision. Only the listener name is updated.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "listener_id": openapi.String,
			"name": openapi.String, "current_name": openapi.String,
		}}}}}
	targetGroupRename := receiptOp("renameLoadBalancerTargetGroup", "Durably accepted load balancer target group rename request requiring independent approval")
	targetGroupRename.Params = submit.Params
	targetGroupRename.Responses["412"] = openapi.Response{Description: "Target group current name, parent instance ownership revision and exclusive link snapshot required"}
	targetGroupRename.Responses["429"] = submit.Responses["429"]
	targetGroupRename.Body = &openapi.RequestBody{Required: true, Description: "account, region, asset_id, target_group_id, current_name and name are required. If-Match uses the parent load balancer ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "target_group_id": openapi.String, "name": openapi.String, "current_name": openapi.String,
		}}}}}
	backendWeight := receiptOp("setLoadBalancerBackendWeight", "Durably accepted single backend member weight change requiring independent approval")
	backendWeight.Params = submit.Params
	backendWeight.Responses["412"] = openapi.Response{Description: "Current weight, exclusive backend group, member key and parent instance ownership revision required"}
	backendWeight.Responses["429"] = submit.Responses["429"]
	backendWeight.Body = &openapi.RequestBody{Required: true, Description: "account, region, asset_id, target_group_id, member_key, current_weight and weight are required. The weight is an integer from 0 to 100, and If-Match uses the parent instance ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "target_group_id": openapi.String, "member_key": openapi.String,
			"current_weight": openapi.Integer, "weight": openapi.Integer,
		}}}}}
	backendDetach := receiptOp("detachLoadBalancerBackend", "Durably accepted single backend member detach request requiring independent approval")
	backendDetach.Params = submit.Params
	backendDetach.Responses["412"] = openapi.Response{Description: "Zero-weight member, exclusive backend group and parent instance current ownership revision required"}
	backendDetach.Responses["429"] = submit.Responses["429"]
	backendDetach.Body = &openapi.RequestBody{Required: true, Description: "account, region, asset_id, target_group_id, member_key and confirm_detach=true are required. If-Match uses the parent load balancer ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "target_group_id": openapi.String, "member_key": openapi.String,
			"confirm_detach": {Type: "boolean"},
		}}}}}
	backendAttach := receiptOp("attachLoadBalancerBackend", "Durably accepted single backend instance attach request requiring independent approval")
	backendAttach.Params = submit.Params
	backendAttach.Responses["412"] = openapi.Response{Description: "Current instance and load balancer ownership revisions and an exclusive backend group snapshot required"}
	backendAttach.Responses["429"] = submit.Responses["429"]
	backendAttach.Body = &openapi.RequestBody{Required: true, Description: "account, region, asset_id, target_group_id, instance_id, instance_revision and port are required. New members get a fixed weight of 0. If-Match uses the parent load balancer ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "target_group_id": openapi.String,
			"instance_id": openapi.String, "instance_revision": openapi.Integer, "port": openapi.Integer,
		}}}}}
	deleteNetwork.Body = &openapi.RequestBody{Required: true, Description: "account, region, asset_id and kind are required. kind is network, subnet or security-group. Security groups must pass confirm_rule_removal=true. If-Match uses the target asset ownership revision. Deletion is rejected while external dependencies exist.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{"account": openapi.String, "region": openapi.String,
				"asset_id": openapi.String, "kind": openapi.String, "confirm_rule_removal": {Type: "boolean"}}}}}}
	revokeRule := receiptOp("revokeSecurityGroupRule", "Durably accepted security group rule revocation requiring independent approval")
	revokeRule.Responses["412"], revokeRule.Responses["429"] = network.Responses["412"], submit.Responses["429"]
	revokeRule.Params = submit.Params
	revokeRule.Body = &openapi.RequestBody{Required: true, Description: "account, region, parent_id and rule_id are required. If-Match uses the parent security group's current ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "parent_id": openapi.String, "rule_id": openapi.String,
		}}}}}
	releaseIP := receiptOp("releaseElasticIP", "Durably accepted elastic IP release requiring independent approval")
	releaseIP.Responses["412"] = openapi.Response{Description: "Missing a valid elastic IP ownership revision, or the revision changed"}
	releaseIP.Responses["429"] = submit.Responses["429"]
	releaseIP.Params = submit.Params
	releaseIP.Body = &openapi.RequestBody{Required: true, Description: "account, region, asset_id and public_address are required. Only unattached pay-as-you-go IPv4 addresses are released. If-Match uses the address's current ownership revision.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "public_address": {Type: "string", Format: "ipv4"},
		}}}}}
	bindIP := receiptOp("bindElasticIP", "Durably accepted elastic IP bind operation requiring independent approval")
	bindIP.Responses["412"] = openapi.Response{Description: "The elastic IP or target instance ownership revision changed"}
	bindIP.Responses["429"] = submit.Responses["429"]
	bindIP.Params = submit.Params
	bindIP.Body = &openapi.RequestBody{Required: true,
		Description: "account, region, asset_id, public_address, instance_id and instance_revision are required. If-Match uses the address ownership revision. Huawei Cloud requires port_id.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
			"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "public_address": {Type: "string", Format: "ipv4"},
			"instance_id": openapi.String, "instance_revision": openapi.Integer, "port_id": {Type: "string", Format: "uuid"},
		}}}}}
	unbindIP := receiptOp("unbindElasticIP", "Durably accepted elastic IP unbind operation requiring independent approval")
	unbindIP.Responses["412"], unbindIP.Responses["429"] = bindIP.Responses["412"], bindIP.Responses["429"]
	unbindIP.Params, unbindIP.Body = bindIP.Params, bindIP.Body
	networkApproval, networkReview, networkEvents, networkRetry := approval, review, events, retryObservation
	networkApproval.OperationID = "decideNetworkApproval"
	networkReview.OperationID = "resolveNetworkOperation"
	networkEvents.OperationID = "listNetworkOperationEvents"
	networkRetry.OperationID = "retryNetworkCreationObservation"
	projectOperations := accountOp("listProjectOperations", "200", "Returns project operations with a next-page cursor. The default order is newest first. Review mode includes approval_expires_at for entries with a deadline. A queue-issue filter includes queue_issue_reason.", false)
	projectOperations.Responses["400"] = openapi.Response{Description: "Invalid filter, page size or cursor"}
	for _, name := range []string{"account", "region", "kind", "action", "status", "cursor"} {
		projectOperations.Params = append(projectOperations.Params, openapi.Param{Name: name, In: "query", Schema: openapi.String})
	}
	projectOperations.Params = append(projectOperations.Params, openapi.Param{Name: "limit", In: "query", Schema: openapi.Integer})
	projectOperations.Params = append(projectOperations.Params, openapi.Param{Name: "queue_issue", In: "query", Schema: openapi.String,
		Description: "anomaly selects missing, expired, dead-lettered or finished queue records; overdue_recovery selects tasks that have met the takeover condition for at least two minutes. Reason codes are missing_task, expired_task, dead_letter, finished_task or lease_recovery_overdue."})
	projectOperations.Params = append(projectOperations.Params, openapi.Param{Name: "review", In: "query", Schema: openapi.String,
		Description: "pending requires the project approver role, omits the requester's own and expired operations, and sorts by earliest deadline then oldest undated request. Cannot be combined with status or queue_issue. Cursors are bound to the reviewer."})
	projectEvents := events
	projectEvents.OperationID = "listProjectOperationEvents"
	projectApproval, projectReview, projectRetry := approval, review, retryObservation
	projectCancellation := accountOp("cancelProjectOperation", "200", "The requester or a project administrator withdrew the operation before dispatch. Repeated withdrawal returns the original terminal receipt.", true)
	projectCancellation.Body = &openapi.RequestBody{Required: true, Description: "Submit an empty JSON object.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object"}}}}
	projectCancellation.Responses["409"] = openapi.Response{Description: "The operation is no longer eligible for withdrawal."}
	projectApproval.OperationID = "decideProjectOperationApproval"
	projectReview.OperationID = "resolveProjectOperation"
	projectRetry.OperationID = "retryProjectCreationObservation"
	batchItem := openapi.Schema{Type: "object", Properties: map[string]openapi.Schema{
		"account": openapi.String, "region": openapi.String, "asset_id": openapi.String, "action": openapi.String,
		"ownership_revision": openapi.Integer, "volume_id": openapi.String, "volume_revision": openapi.Integer,
		"device": openapi.String, "guest_unmounted": {Type: "boolean"},
	}}
	batchBody := &openapi.RequestBody{Required: true, Description: "items holds 1 to 25 instance actions, each providing the account, region, instance ID, action and current ownership revision. Attach and detach also require matching volume revisions. Each instance and each volume may appear at most once in a batch.",
		Content: map[string]openapi.MediaType{"application/json": {Schema: openapi.Schema{Type: "object",
			Properties: map[string]openapi.Schema{"items": {Type: "array", Items: &batchItem}}}}}}
	batchPreview := accountOp("previewOperationBatch", "200", "Per-item admission and approval state under the project snapshot. rollout_blocked indicates that the current account rollout policy does not allow this region and action.", true)
	batchPreview.Body = batchBody
	delete(batchPreview.Responses, "409")
	batchSubmit := receiptOp("submitOperationBatch", "A batch accepted in the same transaction and its operations in submission order")
	batchSubmit.Body = batchBody
	batchSubmit.Params = []openapi.Param{{Name: "Idempotency-Key", In: "header", Required: true, Schema: openapi.String}}
	batchSubmit.Responses["412"] = openapi.Response{Description: "At least one instance or volume ownership revision changed"}
	batchSubmit.Responses["429"] = openapi.Response{Description: "The project's remaining active-operation quota cannot hold the entire batch"}
	auditList := accountOp("listProjectAudit", "200", "Project administrator audit records in descending time order", false)
	auditList.Responses["400"] = openapi.Response{Description: "Invalid filter or continuation cursor"}
	for _, name := range []string{"category", "account", "subject_id", "from", "until"} {
		auditList.Params = append(auditList.Params, openapi.Param{Name: name, In: "query", Schema: openapi.String})
	}
	auditExport := accountOp("exportProjectAudit", "200", "Project audit CSV exported from the same snapshot", false)
	auditExport.Params = append(auditExport.Params, auditList.Params...)
	auditExport.Responses["200"] = openapi.Response{Description: "Audit CSV", Content: map[string]openapi.MediaType{"text/csv": {Schema: openapi.String}}}
	auditExport.Responses["400"] = openapi.Response{Description: "Invalid filter"}
	auditExport.Responses["422"] = openapi.Response{Description: "Matching range exceeds 2000 records"}
	auditList.Params = append(auditList.Params, openapi.Param{Name: "cursor", In: "query", Schema: openapi.String},
		openapi.Param{Name: "limit", In: "query", Schema: openapi.Integer})
	hints := map[string]openapi.Op{
		"GET " + assets.AssetsRoute:                                                      list,
		"GET " + assets.AssetsRoute + "/changes":                                         history,
		"GET " + assets.AssetsRoute + "/export":                                          export,
		"GET " + assets.LargeAssetExportRoute:                                            assets.LargeAssetExportOpenAPI(readAuth, export.Params),
		"PATCH " + assets.AssetsRoute + "/ownership":                                     ownership,
		"GET " + assets.AssetsRoute + "/topology":                                        topology,
		"GET " + assets.DatabaseBackupsRoute:                                             assets.DatabaseBackupsOpenAPI(readAuth),
		"GET " + assets.CacheBackupsRoute:                                                assets.CacheBackupsOpenAPI(readAuth),
		"GET " + operationhttp.CacheRecoverySourcesRoute:                                 operationhttp.CacheRecoverySourcesOpenAPI(readAuth),
		"GET " + assets.DatabaseRestoreWindowsRoute:                                      assets.DatabaseRestoreWindowsOpenAPI(readAuth),
		"GET " + assets.DNSRecordsRoute:                                                  dnsRecords,
		"POST " + operationhttp.BucketEncryptionEnableRoute:                              bucketEncryptionEnable,
		"POST " + operationhttp.BucketPublicAccessBlockEnableRoute:                       bucketPublicAccessBlockEnableOpenAPI(receiptOp("enableBucketPublicAccessBlock", "Request enabling bucket public access block with independent approval"), submit),
		"POST " + operationhttp.BucketVersioningChangeRoute:                              bucketVersioningChange,
		"GET " + assets.BucketVersioningRoute:                                            bucketSetting("readProjectBucketVersioning", "Versioning state is disabled, enabled or suspended."),
		"GET " + assets.BucketEncryptionRoute:                                            bucketSetting("readProjectBucketEncryption", "Default server-side encryption mode is unconfigured, aes256, sm4 or kms."),
		"GET " + assets.BucketRetentionRoute:                                             assets.BucketRetentionOpenAPI(readAuth),
		"GET " + assets.BucketLifecycleRoute:                                             assets.BucketLifecycleOpenAPI(readAuth),
		"GET " + assets.BucketReplicationRoute:                                           bucketSetting("readProjectBucketReplication", "Outgoing source bucket replication is unconfigured, inactive, active or transitioning."),
		"GET " + assets.BucketACLRoute:                                                   bucketSetting("readProjectBucketACL", "Bucket ACL has no public grant, or grants public read, write or access control administration."),
		"GET " + assets.BucketPublicAccessBlockRoute:                                     bucketSetting("readProjectBucketPublicAccessBlock", "Bucket-level public access block is enabled, partial or disabled on supported OSS and OBS buckets."),
		"GET " + assets.ClusterNodePoolsRoute:                                            assets.ClusterNodePoolsOpenAPI(readAuth),
		"GET " + assets.ClusterNamespacePoliciesRoute:                                    assets.ClusterNamespacePoliciesOpenAPI(readAuth),
		"GET " + assets.ClusterWorkloadPoliciesRoute:                                     assets.ClusterWorkloadPoliciesOpenAPI(readAuth),
		"GET " + assets.ClusterVolumeSnapshotsRoute:                                      assets.ClusterVolumeSnapshotsOpenAPI(readAuth),
		"GET " + assets.ClusterStorageClassesRoute:                                       assets.ClusterStorageClassesOpenAPI(readAuth),
		"GET " + assets.ClusterNetworkPoliciesRoute:                                      assets.ClusterNetworkPoliciesOpenAPI(readAuth),
		"GET " + assets.ClusterIngressesRoute:                                            assets.ClusterIngressesOpenAPI(readAuth),
		"GET " + assets.ClusterServicesRoute:                                             assets.ClusterServicesOpenAPI(readAuth),
		"GET " + assets.ClusterClaimsRoute:                                               assets.ClusterClaimsOpenAPI(readAuth),
		"GET " + assets.ClusterNodesRoute:                                                assets.ClusterNodesOpenAPI(readAuth),
		"GET " + assets.ClusterWorkloadsRoute:                                            assets.ClusterWorkloadsOpenAPI(readAuth),
		"GET " + assets.ClusterWorkloadStatusRoute:                                       assets.ClusterWorkloadStatusOpenAPI(readAuth),
		"GET " + assets.LoadBalancerConfigurationRoute:                                   lbConfiguration,
		"POST " + operationhttp.LoadBalancerBackendAttachRoute:                           backendAttach,
		"POST " + operationhttp.LoadBalancerBackendDetachRoute:                           backendDetach,
		"POST " + operationhttp.LoadBalancerBackendWeightRoute:                           backendWeight,
		"POST " + operationhttp.LoadBalancerTargetGroupRenameRoute:                       targetGroupRename,
		"POST " + operationhttp.LoadBalancerTLSPolicyRoute:                               loadBalancerTLSPolicyOpenAPI(receiptOp("setLoadBalancerTLSPolicy", "Durably accepted listener TLS policy change requiring independent approval"), submit),
		"POST " + operationhttp.LoadBalancerListenerRenameRoute:                          listenerRename,
		"POST " + operationhttp.DNSRecordCreationRoute:                                   dnsRecordCreation,
		"POST " + operationhttp.DNSRecordDeletionRoute:                                   dnsRecordDeletion,
		"POST " + operationhttp.WorkloadScaleRoute:                                       workloadScale,
		"POST " + operationhttp.WorkloadRestartRoute:                                     workloadRestart,
		"POST " + operationhttp.CronJobSuspensionRoute:                                   cronJobSuspension,
		"POST " + operationhttp.NodeSchedulingRoute:                                      nodeSchedulingHint(receiptOp, submit),
		"POST " + operationhttp.NodeDrainRoute:                                           nodeDrainHint(receiptOp, submit),
		"POST " + operationhttp.DNSRecordUpdateRoute:                                     dnsRecordUpdate,
		"POST " + operationhttp.DNSRecordStatusRoute:                                     dnsRecordStatus,
		"POST " + operationhttp.BareMetalPXERoute:                                        bareMetalPXE,
		"POST " + operationhttp.BareMetalPowerRoute:                                      bareMetalPower,
		"POST " + operationhttp.CacheRenameRoute:                                         cacheRename,
		"POST " + operationhttp.CacheRecoveryRoute:                                       cacheRecovery,
		"POST " + operationhttp.DatabaseBackupRoute:                                      databaseBackupCreateOpenAPI(receiptOp("createDatabaseBackup", "Request a managed RDS manual full backup with independent approval"), submit),
		"POST " + operationhttp.CacheBackupRoute:                                         cacheBackup,
		"POST " + operationhttp.VolumesRoute:                                             volumeCreate,
		"GET " + operationhttp.VolumeReleasePreviewRoute:                                 volumeReleasePreview,
		"POST " + operationhttp.VolumeReleaseRoute:                                       volumeRelease,
		"GET " + assets.InstanceResizeOptionsRoute:                                       resizeOptions,
		"POST " + assets.InstanceResizeOptionsRoute:                                      refreshResizeOptions,
		"POST " + operationhttp.InstanceResizeRoute:                                      instanceResize,
		"POST " + operationhttp.InstancePowerCorrectionRoute:                             powerCorrection,
		"POST " + operationhttp.VolumeResizeRoute:                                        volumeResize,
		"POST " + operationhttp.DatabaseRenameRoute:                                      databaseRename,
		"POST " + operationhttp.DatabaseRecoveryRoute:                                    assets.DatabaseRecoveryOpenAPI(submit),
		"POST " + operationhttp.LoadBalancerRenameRoute:                                  balancerRename,
		"POST " + accounts.AccountsRoute:                                                 accountOp("registerCloudAccount", "201", "Account pending verification", true),
		"GET " + accounts.AccountsRoute + "/:account":                                    accountOp("getCloudAccount", "200", "Account metadata", false),
		"PATCH " + accounts.AccountsRoute + "/:account":                                  patchAccount,
		"POST " + operationhttp.InstancesRoute:                                           create,
		"POST " + operationhttp.OperationsRoute + "/retire":                              retire,
		"GET " + operationhttp.OperationsRoute + "/retirement-preview":                   retirementPreview,
		"GET " + operationhttp.OperationsRoute + "/deletion-preview":                     preview,
		"POST " + operationhttp.OperationsRoute:                                          submit,
		"GET " + operationhttp.OperationsRoute + "/:operation":                           accountOp("getInstanceOperation", "200", "Project operation status read from the PostgreSQL primary.", false),
		"POST " + operationhttp.OperationsRoute + "/:operation/approval":                 approval,
		"POST " + operationhttp.OperationsRoute + "/:operation/resolution":               review,
		"GET " + operationhttp.OperationsRoute + "/:operation/events":                    events,
		"POST " + operationhttp.OperationsRoute + "/:operation/retry-observation":        retryObservation,
		"POST " + operationhttp.ImagesRoute:                                              imageCreation,
		"POST " + operationhttp.ImagesRoute + "/copy":                                    imageCopy,
		"POST " + operationhttp.ImagesRoute + "/delete":                                  imageDeletion,
		"POST " + operationhttp.SnapshotsRoute + "/rollback":                             rollback,
		"POST " + operationhttp.SnapshotsRoute + "/restore":                              restore,
		"POST " + operationhttp.SnapshotsRoute + "/delete":                               deleteSnapshot,
		"POST " + operationhttp.SnapshotsRoute:                                           snapshot,
		"POST " + operationhttp.NetworkOperationsRoute:                                   network,
		"POST " + operationhttp.NetworkOperationsRoute + "/delete":                       deleteNetwork,
		"POST " + operationhttp.NetworkOperationsRoute + "/revoke-rule":                  revokeRule,
		"POST " + operationhttp.NetworkOperationsRoute + "/release-elastic-ip":           releaseIP,
		"POST " + operationhttp.NetworkOperationsRoute + "/bind-elastic-ip":              bindIP,
		"POST " + operationhttp.NetworkOperationsRoute + "/unbind-elastic-ip":            unbindIP,
		"GET " + operationhttp.NetworkOperationsRoute + "/:operation":                    accountOp("getNetworkOperation", "200", "Project network operation status", false),
		"POST " + operationhttp.NetworkOperationsRoute + "/:operation/approval":          networkApproval,
		"POST " + operationhttp.NetworkOperationsRoute + "/:operation/resolution":        networkReview,
		"GET " + operationhttp.NetworkOperationsRoute + "/:operation/events":             networkEvents,
		"POST " + operationhttp.NetworkOperationsRoute + "/:operation/retry-observation": networkRetry,
		"GET " + operationhttp.ProjectOperationsRoute:                                    projectOperations,
		"GET " + operationhttp.ProjectOperationsRoute + "/:operation":                    accountOp("getProjectOperation", "200", "Project operation status and applicable intent read from the PostgreSQL primary. approval_expires_at records a configured deadline; can_cancel_before_dispatch marks operations the caller can withdraw. dispatch_replayed marks an AWS launch replay and replay_worker_revision is included when its Worker build was stamped. rollout_binding includes captured rollout policy and credential revisions, with both sides for image copy when present. workload_scale_admission contains the submitted snapshot, observed Kubernetes version, and credential and ownership revisions for new scale operations.", false),
		"GET " + operationhttp.ProjectOperationsRoute + "/:operation/events":             projectEvents,
		"POST " + operationhttp.ProjectOperationsRoute + "/:operation/approval":          projectApproval,
		"POST " + operationhttp.ProjectOperationsRoute + "/:operation/resolution":        projectReview,
		"POST " + operationhttp.ProjectOperationsRoute + "/:operation/retry-observation": projectRetry,
		"POST " + operationhttp.ProjectOperationsRoute + "/:operation/cancellation":      projectCancellation,
		"POST " + operationhttp.OperationBatchesRoute + "/preview":                       batchPreview,
		"POST " + operationhttp.OperationBatchesRoute:                                    batchSubmit,
		"GET " + operationhttp.OperationBatchesRoute + "/:batch":                         accountOp("getOperationBatch", "200", "Project batch and current sub-operation states", false),
		"POST " + billinghttp.AllocationRoute:                                            billinghttp.AllocationWriteOpenAPI(writeAuth, false),
		"POST " + billinghttp.AllocationPreviewRoute:                                     billinghttp.AllocationWriteOpenAPI(writeAuth, true),
		"GET " + billinghttp.AllocationRoute:                                             billinghttp.AllocationOpenAPI(readAuth),
		"GET " + billinghttp.BillingRoute:                                                billinghttp.BillingOpenAPI(readAuth),
		"GET " + billinghttp.BillingSummaryRoute:                                         billinghttp.BillingSummaryOpenAPI(readAuth),
		"GET " + billinghttp.ProjectAllocationSummaryRoute:                               billinghttp.ProjectAllocationSummaryOpenAPI(readAuth),
		"POST " + billinghttp.ProjectCloseRoute:                                          billinghttp.ProjectCloseOpenAPI(writeAuth),
		"GET " + governance.AuditRoute:                                                   auditList,
		"GET " + governance.AuditRoute + "/export":                                       auditExport,
		"GET /healthz": {Responses: map[string]openapi.Response{"200": {Description: "Process is alive"}}},
		"GET /readyz": {Responses: map[string]openapi.Response{
			"200": {Description: "Service is ready"}, "503": {Description: "Database or migrations unavailable"},
		}},
		"GET /openapi.json": {Responses: map[string]openapi.Response{"200": {Description: "OpenAPI document"}}},
	}
	if consoleEnabled {
		consolehttp.ConsoleOpenAPI(hints)
	}
	if consoleEnabled && (console.NativeConnect != nil || console.NativeSerial != nil) {
		nativeOpenAPI(hints, accountOp, *console)
	}
	billinghttp.BudgetOpenAPI(hints, readAuth, writeAuth)
	governance.ProjectMembersOpenAPI(hints, readAuth, writeAuth)
	governance.ProjectServiceAccountsOpenAPI(hints, readAuth, writeAuth)
	governance.TenantProjectsOpenAPI(hints, readAuth, writeAuth)
	governance.TenantOrganizationsOpenAPI(hints, readAuth, writeAuth)
	governance.TagPolicyOpenAPI(hints, readAuth, writeAuth)
	operationhttp.ChangeTicketOpenAPI(hints, readAuth, writeAuth)
	hints["GET "+assets.CMDBSnapshotRoute] = assets.CMDBSnapshotOpenAPI()
	hints["GET "+governance.IdleInstancesRoute] = governance.IdleReportOpenAPI(readAuth)
	hints["GET "+governance.IdleResourcesRoute] = governance.IdleResourcesOpenAPI(readAuth)
	hints["GET "+governance.InventoryFreshnessRoute] = governance.InventoryFreshnessOpenAPI(readAuth)
	hints["GET "+operationhttp.OperationEventStreamRoute] = openapi.Op{
		OperationID: "streamProjectOperationEvents", Summary: "Realtime continuation of project operation events", Security: readAuth,
		Params: []openapi.Param{
			{Name: "after", In: "query", Description: "Last-read sequence for the initial connection.", Schema: openapi.String},
			{Name: "Last-Event-ID", In: "header", Description: "Resume sequence. Takes precedence over after when present.", Schema: openapi.String},
			{Name: "Operation-Event-Cursor-Fingerprint", In: "header", Description: "Saved cursor_fingerprint for the effective nonzero sequence, used with Prefer: operation-terminal-status. Successful verification is confirmed by Operation-Event-Cursor-Verified: true.", Schema: openapi.String},
			{Name: "Prefer", In: "header", Description: "Use operation-terminal-status to return the already consumed terminal result without opening a stream.", Schema: openapi.String},
		},
		Responses: map[string]openapi.Response{
			"200": {Description: "Bounded SSE. Each event carries a decimal sequence, status, recorded time, and cursor_fingerprint. Eligible power transitions carry power_evidence. Verified HPA, source bucket replication, and bucket retention rejections carry preflight_evidence. The stream sends access-revoked when reauthorization detects revoked access. If delivery stalls past the page authorization deadline, the stream closes and clients can resume from their last complete event.",
				Content: map[string]openapi.MediaType{"text/event-stream": {Schema: openapi.String}}},
			"204": {Description: "The requested cursor is exactly the last event for a terminal operation. Operation-Status reports succeeded or failed."},
			"400": {Description: "Invalid cursor"}, "401": {Description: "Missing or invalid credential"},
			"403": {Description: "Project or operation not accessible"},
			"409": {Description: "The resume cursor is ahead of available history or its fingerprint no longer matches the event. Operation-Event-Last-Sequence reports the last available sequence. Operation-Event-Cursor-Conflict is diverged for a missing or changed event that is at or before that sequence."},
			"429": {Description: "Tenant connection limit reached. Retry-After provides the retry interval in seconds."},
			"503": {Description: "Process connection limit reached, operation ledger unavailable, or connected to a PostgreSQL standby"},
		},
	}
	hints["GET "+operationhttp.OperationBacklogRoute] = operationhttp.OperationBacklogOpenAPI(readAuth)
	operationhttp.OperationBudgetOpenAPI(hints, readAuth, writeAuth)
	operationhttp.OperationApprovalBatchOpenAPI(hints, readAuth, writeAuth)
	hints["GET "+operationhttp.OperationLatencyRoute] = operationhttp.OperationLatencyOpenAPI(readAuth)
	hints["GET "+operationhttp.ProjectRolloutRoute] = operationhttp.ProjectRolloutOpenAPI(readAuth)
	hints["GET "+accounts.PreflightBindingsRoute] = accounts.PreflightBindingsOpenAPI(readAuth)
	hints["GET "+operationhttp.AdmissionReceiptRoute] = operationhttp.AdmissionReceiptOpenAPI(readAuth)
	hints["GET "+operationhttp.BatchAdmissionReceiptRoute] = operationhttp.BatchAdmissionReceiptOpenAPI(readAuth)
	for _, route := range []string{operationhttp.AdmissionReceiptRoute, operationhttp.BatchAdmissionReceiptRoute, operationhttp.OperationLatencyRoute, operationhttp.ProjectRolloutRoute, operationhttp.ProjectOperationsRoute + "/:operation",
		operationhttp.ProjectOperationsRoute + "/:operation/events", assets.ClusterNodePoolsRoute, assets.ClusterNodesRoute, assets.ClusterClaimsRoute, assets.ClusterServicesRoute, assets.ClusterIngressesRoute, assets.ClusterNamespacePoliciesRoute, assets.ClusterWorkloadPoliciesRoute, assets.ClusterNetworkPoliciesRoute, assets.ClusterStorageClassesRoute, assets.ClusterVolumeSnapshotsRoute,
		assets.ClusterWorkloadsRoute, assets.ClusterWorkloadStatusRoute} {
		key := "GET " + route
		op := hints[key]
		op.Responses = maps.Clone(op.Responses)
		response := op.Responses["200"]
		response.Description += " Clean Git builds include the " + models.BuildRevisionHeader + " response header."
		op.Responses["200"] = response
		hints[key] = op
	}
	hints["GET "+governance.BucketProtectionRoute] = governance.BucketProtectionOpenAPI(readAuth)
	hints["GET "+governance.DatabaseProtectionRoute] = governance.DatabaseProtectionOpenAPI(readAuth)
	hints["GET "+governance.CacheProtectionRoute] = governance.CacheProtectionOpenAPI(readAuth)
	catalogOpenAPI(hints, accountOp)
	alertOpenAPI(hints, accountOp)
	accounts.AccountInventoryOpenAPI(hints, accountOp)
	accounts.InventoryScheduleOpenAPI(hints, accountOp)
	accounts.InventoryEventsOpenAPI(hints, accountOp)
	assets.InstanceDesiredPowerOpenAPI(hints, accountOp)
	assets.InstancePowerManagementOpenAPI(hints, accountOp)
	assets.VolumeManagementOpenAPI(hints, accountOp)
	assets.NetworkManagementOpenAPI(hints, accountOp)
	assets.AssetManagementOpenAPI(hints, accountOp)
	assets.ManagementTakeoverOpenAPI(hints, accountOp)
	assets.InstancePowerDriftOpenAPI(hints, accountOp)
	accounts.AccountRolloutOpenAPI(hints, accountOp)
	accounts.TagAssignmentOpenAPI(hints, accountOp)
	operationhttp.BareMetalDeploymentHints(hints, accountOp)
	operationhttp.BareMetalReclaimHints(hints, accountOp)
	kvmapp.OpenAPIHints(hints, accountOp)
	localObservationHints(hints, accountOp)
	doc, err := generator.GenerateStrict(app.Routes(), hints)
	if err != nil {
		return err
	}
	doc.Info = openapi.Info{Title: "Cloud Manager API", Version: "1.0.0"}
	encoded, err = openapi.MarshalJSON(doc)
	return err
}

func describeOperationReceipt(op openapi.Op) openapi.Op {
	response := op.Responses["202"]
	response.Description += " When physical standby verification is enabled the response includes " +
		models.OperationReceiptAssuranceHeader + ": " + models.OperationReceiptStandbyAssurance +
		". Clean Git builds include " + models.BuildRevisionHeader + "."
	op.Responses["202"] = response
	return op
}

func nativeOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op, console consolehttp.ConsoleConfig) {
	list := operation("listConsoleGrants", "200", "Project native console access grant", false)
	list.Params = []openapi.Param{{Name: "after", In: "query", Schema: openapi.String}, {Name: "limit", In: "query", Schema: openapi.Integer}}
	list.Responses["400"] = openapi.Response{Description: "Invalid paging parameter"}
	get := operation("getConsoleGrant", "200", "Access grant and current revision ETag", false)
	get.Responses["400"] = openapi.Response{Description: "Invalid grant ID"}
	request := operation("requestConsoleGrant", "201", "Submitted native console access grant", true)
	match := openapi.Param{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}
	request.Params = []openapi.Param{match, {Name: "Idempotency-Key", In: "header", Required: true, Schema: openapi.String}}
	request.Body = transport.ServiceCatalogBody([]string{"account", "region", "asset_id", "purpose"}, false)
	if console.NativeSerial != nil {
		request.Body.Description += ". AWS instances require ssh_public_key and allow service credentials with project execution permission"
		request.Body.Content["application/json"].Schema.Properties["ssh_public_key"] = openapi.String
	} else {
		request.Security = []openapi.SecurityRequirement{{"consoleSession": {}, "consoleCSRF": {}}}
	}
	decide := operation("decideConsoleGrant", "200", "Independent approval decision and the updated grant", true)
	decide.Params = []openapi.Param{match}
	decide.Body = transport.ServiceCatalogBody([]string{"decision"}, false)
	revoke := operation("revokeConsoleGrant", "200", "Revoked access grant", true)
	revoke.Params = []openapi.Param{match}
	for _, endpoint := range []*openapi.Op{&request, &decide, &revoke} {
		endpoint.Responses["412"] = openapi.Response{Description: "Current resource or authorization revision is no longer valid"}
	}
	delete(revoke.Responses, "413")
	delete(revoke.Responses, "415")
	hints["GET "+consolehttp.NativeRoute] = list
	hints["POST "+consolehttp.NativeRoute] = request
	hints["GET "+consolehttp.NativeRoute+"/:grant"] = get
	hints["POST "+consolehttp.NativeRoute+"/:grant/approval"] = decide
	hints["POST "+consolehttp.NativeRoute+"/:grant/revoke"] = revoke
	if console.NativeConnect != nil {
		availability := operation("getNativeConsoleAvailability", "200", "Configured VNC access and current instance ownership revision", false)
		availability.Security = []openapi.SecurityRequirement{{"consoleSession": {}}}
		availability.Responses["400"] = openapi.Response{Description: "Invalid instance target"}
		availability.Responses["403"] = openapi.Response{Description: "Browser identity, project, instance or regional console configuration unavailable"}
		for _, name := range []string{"account", "region", "asset_id"} {
			availability.Params = append(availability.Params, openapi.Param{Name: name, In: "query", Required: true, Schema: openapi.String})
		}
		hints["GET "+consolehttp.NativeRoute+"/availability"] = availability
		stream := operation("streamNativeInstanceConsole", "101", "Same-origin WebSocket relay consuming a single-use approved OpenStack or three-cloud noVNC grant. The relay rechecks authorization after the provider handshake and closes both connections when it detects revoked access.", false)
		stream.Security = []openapi.SecurityRequirement{{"consoleSession": {}}}
		stream.Responses["400"] = openapi.Response{Description: "Invalid WebSocket handshake"}
		stream.Responses["412"] = openapi.Response{Description: "Access grant expired, already used or revoked"}
		hints["GET "+consolehttp.NativeRoute+"/:grant/stream"] = stream
	}
	if console.NativeSerial != nil {
		issue := operation("activateAWSSerialConsoleKey", "200", "AWS received the SSH public key; returns the grant and short-lived SSH connection parameters", true)
		issue.Params = []openapi.Param{match}
		issue.Body = transport.ServiceCatalogBody([]string{"ssh_public_key"}, false)
		issue.Responses["412"] = openapi.Response{Description: "Access grant expired, already used, revoked or revision changed"}
		issue.Responses["503"] = openapi.Response{Description: "Issuance failed or the vendor result is uncertain; the grant state may be queried"}
		delete(issue.Responses, "409")
		hints["POST "+consolehttp.NativeRoute+"/:grant/serial-key"] = issue
	}
}

func alertOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	list := operation("listProjectAlerts", "200", "Project alerts and a continuation position in descending occurrence order", false)
	list.Params = []openapi.Param{
		{Name: "status", In: "query", Description: "active, open, acknowledged, resolved or all; defaults to active", Schema: openapi.String},
		{Name: "rule", In: "query", Description: "operation_review, operation_delayed, operation_queue_recovery, operation_queue_anomaly, scan_failures, scan_stale, " +
			"bucket_encryption_unconfigured, bucket_versioning_inactive, bucket_acl_public, bucket_public_access_block_incomplete, " +
			"bucket_replication_not_active, bucket_lifecycle_expiration_configured, bucket_retention_incomplete, " +
			"database_backup_coverage, database_restore_coverage, cache_backup_coverage, tag_noncompliant, instance_power_drift, bare_metal_health, " +
			"bare_metal_storage_health, bare_metal_fan_health, bare_metal_power_supply_health, bare_metal_temperature_health, bare_metal_memory_health, bare_metal_processor_health, kubernetes_node_not_ready, " +
			"kubernetes_node_condition, kubernetes_deployment_rollout_deadline, kubernetes_job_failed, or for administrators billing_budget_warning, billing_budget_exceeded", Schema: openapi.String},
		{Name: "after", In: "query", Schema: openapi.String},
		{Name: "limit", In: "query", Schema: openapi.Integer},
	}
	list.Responses["400"] = openapi.Response{Description: "Invalid filter or continuation position"}
	get := operation("getProjectAlert", "200", "Alert details and the current revision ETag. Node readiness and node condition alerts include the cluster asset_id and node_uid. Node condition alerts carry memory_pressure, disk_pressure, pid_pressure, or network_unavailable in source_status. Deployment rollout and Job failure alerts include asset_id and workload_uid. Job failure source_status is backoff_limit_exceeded, deadline_exceeded, pod_failure_policy, or failed. Power drift, cache backup coverage, bare-metal hardware and bare-metal storage health alerts also include asset_id. These rules and bucket_public_access_block_incomplete include resolution_reason when closed. Bare-metal hardware and storage health alerts can close with severity_changed. Scan failure and staleness alerts closed by the current controller include aligned or monitoring_ended. Budget alerts include billing period, source, currency and cost basis.", false)
	get.Responses["400"] = openapi.Response{Description: "Invalid alert ID"}
	ack := operation("acknowledgeProjectAlert", "200", "Administrator acknowledged the alert; returns the new revision ETag", true)
	ack.Params = []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}}
	ack.Responses["412"] = openapi.Response{Description: "Current unacknowledged alert revision required"}
	delete(ack.Responses, "409")
	delete(ack.Responses, "413")
	delete(ack.Responses, "415")
	hints["GET "+governance.AlertsRoute] = list
	hints["GET "+governance.AlertsRoute+"/:alert"] = get
	hints["POST "+governance.AlertsRoute+"/:alert/acknowledgement"] = ack
}

func catalogOpenAPI(hints map[string]openapi.Op, operation func(string, string, string, bool) openapi.Op) {
	list := operation("listServiceCatalog", "200", "Project catalog page ordered by template ID", false)
	list.Params = []openapi.Param{
		{Name: "after", In: "query", Schema: openapi.String},
		{Name: "limit", In: "query", Schema: openapi.Integer},
		{Name: "include_disabled", In: "query", Schema: openapi.Boolean},
	}
	list.Responses["400"] = openapi.Response{Description: "Invalid query parameter"}
	current := operation("getServiceCatalogTemplate", "200", "Current template and its revision ETag", false)
	history := operation("getServiceCatalogVersion", "200", "Administrator reads an immutable template version", false)
	for _, endpoint := range []openapi.Op{current, history} {
		endpoint.Responses["400"] = openapi.Response{Description: "Invalid template ID or version"}
	}
	create := operation("createServiceCatalogTemplate", "201", "First template version published, returning ETag and Location", true)
	publish := operation("publishServiceCatalogVersion", "200", "New version published, returning the current revision ETag", true)
	retire := operation("retireServiceCatalogTemplate", "200", "Template retired, returning the current revision ETag", true)
	specFields := []string{"title", "account", "region", "image_id", "size", "network_id", "security_group_id"}
	create.Body = transport.ServiceCatalogBody(append([]string{"id"}, specFields...), false)
	publish.Body = transport.ServiceCatalogBody(specFields, false)
	for _, endpoint := range []*openapi.Op{&publish, &retire} {
		endpoint.Params = []openapi.Param{{Name: "If-Match", In: "header", Required: true, Schema: openapi.String}}
		endpoint.Responses["412"] = openapi.Response{Description: "Current catalog revision required"}
		delete(endpoint.Responses, "409")
	}
	delete(retire.Responses, "413")
	delete(retire.Responses, "415")
	launch := describeOperationReceipt(operation("launchServiceCatalogInstance", "202", "Durably accepted instance operation with the template origin", true))
	launch.Params = []openapi.Param{{Name: "Idempotency-Key", In: "header", Required: true, Schema: openapi.String}}
	launch.Body = transport.ServiceCatalogBody([]string{"version", "name"}, true)
	launch.Responses["409"] = openapi.Response{Description: "Idempotency key already used by another request"}
	launch.Responses["412"] = openapi.Response{Description: "The new request requires the currently enabled template version"}
	launch.Responses["429"] = openapi.Response{Description: "Active operation or managed instance quota is exhausted"}
	hints["GET "+accounts.CatalogRoute] = list
	hints["POST "+accounts.CatalogRoute] = create
	hints["GET "+accounts.CatalogItemRoute] = current
	hints["PUT "+accounts.CatalogItemRoute] = publish
	hints["DELETE "+accounts.CatalogItemRoute] = retire
	hints["GET "+accounts.CatalogItemRoute+"/versions/:version"] = history
	hints["POST "+accounts.CatalogItemRoute+"/launch"] = launch
}
