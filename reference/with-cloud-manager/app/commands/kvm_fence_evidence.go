package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"

	"with-cloud-manager/app/clients/projecthttp"
	kvmapp "with-cloud-manager/app/kvm"
	"with-cloud-manager/app/models"
	"with-cloud-manager/internal/kvm"
)

type fenceEvidenceReport struct {
	Version          int                `json:"version"`
	Tenant           string             `json:"tenant"`
	Project          string             `json:"project"`
	Site             string             `json:"site"`
	Host             string             `json:"host"`
	HostUUID         string             `json:"host_uuid"`
	SnapshotRevision int64              `json:"snapshot_revision"`
	APIRevision      string             `json:"api_revision,omitempty"`
	Request          kvm.HostFenceEvent `json:"request"`
	Confirmation     kvm.HostFenceEvent `json:"confirmation"`
	RejoinRequest    kvm.HostFenceEvent `json:"rejoin_request"`
	RejoinApproval   kvm.HostFenceEvent `json:"rejoin_approval"`
	Isolation        releaseArtifact    `json:"isolation"`
	Rejoin           releaseArtifact    `json:"rejoin"`
}

func runHostFenceEvidenceCheck(ctx context.Context, base *url.URL, args []string, token string,
	output io.Writer, transport http.RoundTripper) (retErr error) {
	usage := errors.New(operationsUsage)
	if len(args) < 4 {
		return usage
	}
	plan, err := kvmapp.PlanKVMRequest(base, []string{"get-host-fence", args[0], args[1], args[2], args[3]})
	if err != nil {
		return usage
	}
	report := fenceEvidenceReport{Version: 1, Tenant: args[0], Project: args[1], Site: args[2], Host: args[3]}
	flags := flag.NewFlagSet("operations verify-host-fence-evidence", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&report.HostUUID, "host-uuid", "", "")
	flags.StringVar(&report.APIRevision, "api-revision", "", "")
	directory := flags.String("artifacts", "", "")
	isolation := flags.String("isolation", "", "")
	rejoin := flags.String("rejoin", "", "")
	confirmation := flags.Int64("fence-revision", 0, "")
	approval := flags.Int64("rejoin-revision", 0, "")
	if flags.Parse(args[4:]) != nil || flags.NArg() != 0 || len(report.HostUUID) != 36 || !models.ValidRequestSegment(report.HostUUID) ||
		*confirmation < 2 || *approval < *confirmation || *approval-*confirmation < 2 ||
		*directory == "" || *isolation == "" || *rejoin == "" || *isolation == *rejoin ||
		(report.APIRevision != "" && !models.ValidBuildRevision(report.APIRevision)) {
		return usage
	}

	var revisionCheck *releaseRevisionTransport
	if report.APIRevision != "" {
		if transport == nil {
			transport = http.DefaultTransport
		}
		revisionCheck = &releaseRevisionTransport{next: transport, expected: report.APIRevision}
		transport = revisionCheck
	}
	if err := report.readEvents(ctx, plan, token, transport, *confirmation, *approval); err != nil {
		if revisionCheck != nil && revisionCheck.hasRejected() {
			return errors.New("host fence API build revision was not verified")
		}
		return err
	}
	if !report.hasApprovedLifecycle() {
		return errors.New("fence and rejoin revisions do not identify an independently approved lifecycle")
	}
	report.Isolation = releaseArtifact{Path: *isolation, SHA256: report.Confirmation.EvidenceSHA256}
	report.Rejoin = releaseArtifact{Path: *rejoin, SHA256: report.RejoinRequest.EvidenceSHA256}
	if !report.Isolation.valid() || !report.Rejoin.valid() || report.Isolation.SHA256 == report.Rejoin.SHA256 {
		return errors.New("invalid or repeated host fence evidence")
	}
	root, err := os.OpenRoot(*directory)
	if err != nil {
		return errors.New("cannot open host fence evidence directory")
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	archive := releaseArchive{root: root, digests: make(map[string]string)}
	if !archive.verify(report.Isolation) {
		return errors.New("isolation file does not match the fence confirmation")
	}
	if !archive.verify(report.Rejoin) {
		return errors.New("rejoin file does not match the approved rejoin request")
	}
	return json.NewEncoder(output).Encode(report)
}

func (r *fenceEvidenceReport) readEvents(ctx context.Context, plan projecthttp.Request, token string,
	transport http.RoundTripper, confirmation, approval int64) error {
	found, err := r.readFenceHistory(ctx, plan, token, transport, []int64{confirmation - 1, confirmation, approval - 1, approval})
	if err != nil {
		return err
	}
	r.Request, r.Confirmation = found[confirmation-1], found[confirmation]
	r.RejoinRequest, r.RejoinApproval = found[approval-1], found[approval]
	return nil
}

func (r *fenceEvidenceReport) readFenceHistory(ctx context.Context, plan projecthttp.Request, token string,
	transport http.RoundTripper, revisions []int64) (map[int64]kvm.HostFenceEvent, error) {
	found := make(map[int64]kvm.HostFenceEvent, len(revisions))
	target := *plan.Target
	plan.Target = &target
	query := url.Values{"limit": {"100"}}
	var oldest int64
	for {
		target.RawQuery = query.Encode()
		var payload bytes.Buffer
		if err := projecthttp.Run(ctx, plan, token, nil, &payload, transport); err != nil {
			return nil, err
		}
		var page kvm.HostFenceHistory
		if !models.DecodeUniqueJSONObject(payload.Bytes(), &page, false) || page.Host.ID != r.Host || page.Host.Site != r.Site ||
			page.Host.UUID != r.HostUUID || page.SnapshotRevision < revisions[len(revisions)-1] || page.Host.Revision < page.SnapshotRevision ||
			page.Events == nil || len(page.Events) > 100 || (page.Next != "" && len(page.Events) == 0) {
			return nil, errors.New("invalid or mismatched host fence history")
		}
		if r.SnapshotRevision == 0 {
			r.SnapshotRevision = page.SnapshotRevision
		} else if r.SnapshotRevision != page.SnapshotRevision {
			return nil, errors.New("host fence history snapshot changed")
		}
		for _, event := range page.Events {
			if event.Revision < 1 || event.Revision > page.SnapshotRevision ||
				(oldest != 0 && event.Revision >= oldest) || event.Generation < 1 || event.Generation > page.Host.Generation ||
				event.Actor == "" || event.OccurredAt.IsZero() {
				return nil, errors.New("invalid event in host fence history")
			}
			oldest = event.Revision
			if slices.Contains(revisions, event.Revision) {
				found[event.Revision] = event
			}
		}
		if page.Next == "" || oldest <= revisions[0] {
			break
		}
		if !models.ValidRequestSegment(page.Next) || page.Next == query.Get("after") {
			return nil, errors.New("invalid host fence history continuation")
		}
		query.Set("after", page.Next)
	}
	return found, nil
}

func (r fenceEvidenceReport) hasApprovedLifecycle() bool {
	generation := r.Confirmation.Generation
	return r.Request.Action == "request" && r.Confirmation.Action == "confirm" &&
		r.RejoinRequest.Action == "request-rejoin" && r.RejoinApproval.Action == "approve-rejoin" &&
		generation > 1 && r.Request.Generation == generation && r.RejoinRequest.Generation == generation &&
		r.RejoinApproval.Generation-1 == generation && r.Request.Actor != r.Confirmation.Actor &&
		r.RejoinRequest.Actor != r.RejoinApproval.Actor && r.RejoinRequest.ReplacementAgent != ""
}
