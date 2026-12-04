package kubernetes

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"with-cloud-manager/internal/provider"
)

func TestServiceAccountBindingChecksAPIIdentityBeforeWorkloadReads(t *testing.T) {
	account := ServiceAccountBinding{Namespace: "work", Name: "reader", UID: "reader-object-uid"}
	for _, tc := range []struct {
		name, username, uid string
		status              int
		want                provider.FailureKind
	}{
		{name: "matches", username: account.username(), uid: account.UID, status: http.StatusCreated},
		{name: "other-account", username: "system:serviceaccount:work:writer", uid: "writer-object-uid", status: http.StatusCreated, want: provider.Unauthorized},
		{name: "recreated-account", username: account.username(), uid: "replacement-object-uid", status: http.StatusCreated, want: provider.Unauthorized},
		{name: "missing-uid", username: account.username(), status: http.StatusCreated, want: provider.Unauthorized},
		{name: "permission-denied", status: http.StatusForbidden, want: provider.Unauthorized},
		{name: "temporary-failure", status: http.StatusServiceUnavailable, want: provider.Transient},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reviewCount, anchorCount atomic.Int32
			cfg := fixtureConfig(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.URL.Path == selfSubjectReviewPath && r.Method == http.MethodPost:
					reviewCount.Add(1)
					w.WriteHeader(tc.status)
					_, _ = fmt.Fprintf(w, `{"apiVersion":"authentication.k8s.io/v1","kind":"SelfSubjectReview","status":{"userInfo":{"username":%q,"uid":%q}}}`, tc.username, tc.uid)
				case r.URL.Path == "/api/v1/namespaces/anchor" && r.Method == http.MethodGet:
					anchorCount.Add(1)
					_, _ = w.Write([]byte(`{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"anchor","uid":"anchor-fixture-uid"}}`))
				default:
					t.Error("unexpected request before the credential was verified")
					http.NotFound(w, r)
				}
			}))
			cfg.ServiceAccount = &account
			client, err := NewClient(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer client.CloseIdleConnections()
			var identityBudget int
			client.SetReadBudget(func(_ context.Context, identity bool) error {
				if !identity {
					t.Error("identity request charged as a data read")
				}
				identityBudget++
				return nil
			})
			if tc.want == "" {
				if err := client.checkIdentity(t.Context()); err != nil || anchorCount.Load() != 1 || identityBudget != 2 {
					t.Fatalf("verified ServiceAccount did not proceed to cluster verification: %v", err)
				}
			} else if _, err := client.ReadWorkloads(t.Context()); !provider.IsFailure(err, tc.want) || anchorCount.Load() != 0 || identityBudget != 1 {
				t.Fatalf("rejected credential proceeded past identity check: %v", err)
			}
			if reviewCount.Load() != 1 {
				t.Fatal("each identity check must perform one SelfSubjectReview")
			}
		})
	}
}

func TestBoundReadAndWriteCredentialsRequireDifferentServiceAccounts(t *testing.T) {
	reader := fixtureConfig(t, http.NotFoundHandler())
	reader.ServiceAccount = &ServiceAccountBinding{Namespace: "work", Name: "reader", UID: "reader-object-uid"}
	for _, tc := range []struct {
		name    string
		account *ServiceAccountBinding
		allowed bool
	}{
		{name: "independent", account: &ServiceAccountBinding{Namespace: "work", Name: "writer", UID: "writer-object-uid"}, allowed: true},
		{name: "same-account", account: reader.ServiceAccount},
		{name: "same-name-new-uid", account: &ServiceAccountBinding{Namespace: "work", Name: "reader", UID: "replacement-object-uid"}},
		{name: "same-uid-other-name", account: &ServiceAccountBinding{Namespace: "work", Name: "writer", UID: "reader-object-uid"}},
		{name: "unbound-writer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writer := reader
			writer.Token, writer.ServiceAccount = "other-private-token", tc.account
			scaler, scaleErr := NewScaleClient(reader, &ScaleWriterConfig{Config: writer, MaxReplicas: 3})
			restart, restartErr := NewWorkloadRestartClient(reader, &writer)
			scheduler, nodeErr := NewNodeSchedulingClient(reader, &NodeSchedulingWriter{Token: writer.Token, ServiceAccount: writer.ServiceAccount, Names: []string{"node"}})
			drainer, drainErr := NewPodEvictionClient(reader, "test-site", &PodEvictionWriter{Token: writer.Token, ServiceAccount: writer.ServiceAccount,
				Nodes: []string{"node"}, Namespaces: []string{"work"}})
			for _, err := range []error{scaleErr, restartErr, nodeErr, drainErr} {
				if tc.allowed && err != nil || !tc.allowed && !provider.IsFailure(err, provider.Unauthorized) {
					t.Fatalf("unexpected role binding decision: %v", err)
				}
			}
			if tc.allowed {
				defer scaler.CloseIdleConnections()
				defer restart.CloseIdleConnections()
				defer scheduler.CloseIdleConnections()
				defer drainer.CloseIdleConnections()
			}
		})
	}
}

func TestServiceAccountBindingChangesWatchBinding(t *testing.T) {
	cfg := fixtureConfig(t, http.NotFoundHandler())
	bound := cfg
	bound.ServiceAccount = &ServiceAccountBinding{Namespace: "work", Name: "reader", UID: "reader-object-uid"}
	before, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer before.CloseIdleConnections()
	after, err := NewClient(bound)
	if err != nil {
		t.Fatal(err)
	}
	defer after.CloseIdleConnections()
	if before.ObservationBinding() == after.ObservationBinding() {
		t.Fatal("watch reused the checkpoint from an unbound credential")
	}
	bound.ServiceAccount.UID = ""
	if _, err := NewClient(bound); err == nil || after.config.ServiceAccount.UID == "" {
		t.Fatal("client did not validate and pin the configured ServiceAccount")
	}
}
