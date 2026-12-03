package commands

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"with-cloud-manager/app/clients/projecthttp"
	"with-cloud-manager/app/models"
)

func runPrepareSharedStorageRelease(parent context.Context, base *url.URL, args []string, token string,
	input io.Reader, output io.Writer, transport http.RoundTripper) (retErr error) {
	usage := errors.New(operationsUsage)
	if len(args) < 2 || !models.ValidRequestSegment(args[0]) || !models.ValidRequestSegment(args[1]) {
		return usage
	}
	flags := flag.NewFlagSet("operations prepare-shared-storage-release", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	policyPath := flags.String("policy", "", "")
	archivePath := flags.String("artifacts", "", "")
	draftName := flags.String("draft", "", "")
	if flags.Parse(args[2:]) != nil || flags.NArg() != 0 || *policyPath == "" || *archivePath == "" ||
		!validReleaseArtifactPath(*draftName) || len(*draftName) > 80 || strings.Contains(*draftName, "/") {
		return usage
	}
	if !projecthttp.ValidToken(token) {
		return errors.New("a valid CLOUD_MANAGER_API_TOKEN is required")
	}
	rawPolicy, err := readReleaseFile(*policyPath, maxReleasePolicy)
	if err != nil {
		return err
	}
	policy, _, err := readSharedStorageReleasePolicy(rawPolicy, base, args[0], args[1])
	if err != nil {
		return err
	}
	rawSelection, err := projecthttp.ReadInput(input, maxReleaseEvidence)
	if err != nil {
		return err
	}
	var selection sharedStorageReleaseSelection
	if !models.DecodeUniqueJSONObject(rawSelection, &selection, true) || selection.Version != 1 || selection.Trial != policy.Trial ||
		len(selection.Hosts) != len(policy.Hosts) {
		return errors.New("shared storage release selection does not match the approved trial")
	}
	root, err := os.OpenRoot(*archivePath)
	if err != nil {
		return errors.New("cannot open KVM shared storage evidence directory")
	}
	defer func() { retErr = errors.Join(retErr, root.Close()) }()
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	archive := releaseArchive{root: root, digests: make(map[string]string)}
	trace, rollback, err := selectSharedStorageSourceFiles(ctx, archive, policy, selection)
	if err != nil {
		return err
	}
	logs, err := readSharedStorageWitnessLogs(ctx, archive, selection.WitnessLogs)
	if err != nil {
		return err
	}
	draft, err := beginSharedStorageDraft(root, *draftName)
	if err != nil {
		return err
	}
	published := false
	defer func() { retErr = errors.Join(retErr, draft.close(published)) }()
	if err := draft.addWitnessEvents(&trace, logs); err != nil {
		return err
	}
	document, err := json.MarshalIndent(trace, "", "  ")
	if err != nil || len(document)+1 > maxReleaseEvidence {
		return errors.New("prepared shared storage trace exceeds output bounds")
	}
	traceRef, err := draft.write("trace.json", append(document, '\n'))
	if err != nil {
		return err
	}
	signed := signedSharedStorageRelease{Version: 1, PolicySHA256: releaseSHA256(rawPolicy), Trace: traceRef, Rollback: rollback}
	// 使用独立读取核对原件当前内容，避免沿用选取阶段的摘要缓存。
	verificationArchive := releaseArchive{root: root, digests: make(map[string]string)}
	measurements, err := verifySharedStorageTrace(verificationArchive, policy, signed)
	if err != nil {
		return err
	}
	if transport == nil {
		transport = http.DefaultTransport
	}
	check := &releaseRevisionTransport{next: transport, expected: policy.APIRevision}
	if _, err := verifySharedStorageLive(ctx, base, token, check, policy, measurements); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := draft.sync(); err != nil {
		return err
	}
	document, err = json.MarshalIndent(signed, "", "  ")
	if err != nil {
		return err
	}
	document = append(document, '\n')
	n, err := output.Write(document)
	if err != nil {
		return err
	}
	if n != len(document) {
		return io.ErrShortWrite
	}
	published = true
	return nil
}
