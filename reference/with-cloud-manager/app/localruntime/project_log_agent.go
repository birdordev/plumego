package localruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/delivery"
	"with-cloud-manager/internal/provider"
)

func (a agent) pollProjectLogs(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	token, err := a.token()
	if err != nil {
		return err
	}
	var reply bytes.Buffer
	if err := projecthttp.Run(ctx, projecthttp.Request{Target: a.target.JoinPath("native-project-log-claim"),
		Method: http.MethodPost, Status: http.StatusOK}, token, nil, &reply, a.transport); err != nil {
		return err
	}
	var claim projectLogClaim
	if err := json.Unmarshal(reply.Bytes(), &claim); err != nil {
		return errors.Join(errObservation, err)
	}
	work := claim.Work
	if work == nil {
		return nil
	}
	if !validLabel.MatchString(work.ID) || !delivery.ValidNativeProjectName(work.Name) ||
		!validLabel.MatchString(work.Version) || !validSHA(work.Revision) ||
		!validLabel.MatchString(claim.Lease) || !time.Now().Before(work.ExpiresAt) {
		return errObservation
	}
	readCtx, stop := context.WithTimeout(ctx, 12*time.Second)
	records, readErr := readProjectJournal(readCtx, a.config, *work)
	stop()
	receipt := projectLogReceipt{Lease: claim.Lease, Status: "unavailable"}
	if readErr == nil {
		receipt.Status, receipt.Lines = "ready", records
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return errors.Join(readErr, err)
	}
	return errors.Join(readErr, projecthttp.Run(ctx, projecthttp.Request{Target: a.target.JoinPath("native-project-log-results", work.ID),
		Method: http.MethodPut, Status: http.StatusOK, Body: raw}, token, nil, io.Discard, a.transport))
}

func readProjectJournal(ctx context.Context, cfg collectorConfig, job ProjectLog) ([]provider.DiagnosticLine, error) {
	if !cleanAbsolute(cfg.ProjectLogJournalctl) {
		return nil, errConfig
	}
	paths, err := cfg.projectReleasePaths()
	if err != nil {
		return nil, err
	}
	profile, err := findProjectReleaseProfile(paths, OperationPlan{Target: job.Name, Version: job.Version})
	if err != nil {
		return nil, err
	}
	source, err := delivery.ResolveProjectLogSource(ctx, profile, job.Revision)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, cfg.ProjectLogJournalctl, "--system", "--boot=0", "--no-pager", "--quiet", "--since=-15min",
		"--lines="+strconv.Itoa(projectLogLimit), "--output=json",
		"--output-fields=MESSAGE,PRIORITY,_SYSTEMD_UNIT,_SYSTEMD_INVOCATION_ID",
		"--", "_SYSTEMD_UNIT="+source.Unit, "_SYSTEMD_INVOCATION_ID="+source.Invocation)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "SYSTEMD_COLORS=0"}
	output := limitedOutput{left: 1 << 20}
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return nil, errors.Join(errObservation, err)
	}
	records, err := projectJournalLines(output.Bytes(), source)
	if err != nil {
		return nil, err
	}
	current, err := delivery.ResolveProjectLogSource(ctx, profile, job.Revision)
	if err != nil || current != source {
		return nil, errors.Join(ErrConflict, err)
	}
	return records, nil
}

func projectJournalLines(raw []byte, source delivery.ProjectLogSource) ([]provider.DiagnosticLine, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	lines := make([]provider.DiagnosticLine, 0, projectLogLimit)
	for {
		var entry struct {
			At         string          `json:"__REALTIME_TIMESTAMP"`
			Unit       string          `json:"_SYSTEMD_UNIT"`
			Invocation string          `json:"_SYSTEMD_INVOCATION_ID"`
			Priority   string          `json:"PRIORITY"`
			Message    json.RawMessage `json:"MESSAGE"`
		}
		err := decoder.Decode(&entry)
		if errors.Is(err, io.EOF) {
			return lines, nil
		}
		at, timeErr := strconv.ParseInt(entry.At, 10, 64)
		if err != nil || timeErr != nil || at <= 0 || len(lines) == projectLogLimit || entry.Unit != source.Unit || entry.Invocation != source.Invocation {
			return nil, errObservation
		}
		line := provider.DiagnosticLine{Time: time.UnixMicro(at).UTC(), Level: journalPriority(entry.Priority), Code: "other"}
		var text string
		if len(entry.Message) > 0 && entry.Message[0] == '"' {
			if err := json.Unmarshal(entry.Message, &text); err != nil {
				return nil, errObservation
			}
			line.Code = provider.DiagnosticCode(strings.TrimSpace(text))
		}
		lines = append(lines, line)
	}
}

func journalPriority(priority string) string {
	switch priority {
	case "0", "1", "2", "3":
		return "error"
	case "4":
		return "warn"
	case "5", "6":
		return "info"
	case "7":
		return "debug"
	default:
		return "unknown"
	}
}
