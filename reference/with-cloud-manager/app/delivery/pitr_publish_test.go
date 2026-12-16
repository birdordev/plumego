//go:build linux || darwin

package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPITRPublicationRechecksStageAfterAuthorization(t *testing.T) {
	for _, scenario := range []string{"unchanged", "seal", "receipt", "occupied", "replaced", "canceled", "revoked_during_seal", "late_receipt"} {
		t.Run(scenario, func(t *testing.T) {
			parent, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := parent.Close(); err != nil {
					t.Error(err)
				}
			})
			stage := "stage"
			if err := parent.Mkdir(stage, 0700); err != nil {
				t.Fatal(err)
			}
			opened, err := parent.OpenRoot(stage)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := opened.Close(); err != nil {
					t.Error(err)
				}
			})
			const target, receipt, control = "restored", "recovery-report.json", "control"
			contents := []byte(`{"restored":true}`)
			if err := errors.Join(opened.WriteFile(receipt, contents, 0600), opened.WriteFile(control, []byte("clean"), 0600)); err != nil {
				t.Fatal(err)
			}
			var scanned bool
			seal := func(_ context.Context, root *os.Root) (string, error) {
				scanned = true
				data, err := root.ReadFile(control)
				return string(data), err
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var occupied os.FileInfo
			var authorizations int
			revoked := errors.New("approval revoked during seal verification")
			authorize := func(context.Context) error {
				authorizations++
				if authorizations == 2 {
					if !scanned {
						return errors.New("second authorization happened before the seal scan")
					}
					switch scenario {
					case "revoked_during_seal":
						return revoked
					case "late_receipt":
						return opened.WriteFile(receipt, []byte(`{"restored":null}`), 0600)
					}
					return nil
				}
				switch scenario {
				case "seal":
					return opened.WriteFile(control, []byte("dirty"), 0600)
				case "receipt":
					return opened.WriteFile(receipt, []byte(`{"restored":null}`), 0600)
				case "occupied":
					if err := parent.Mkdir(target, 0700); err != nil {
						t.Fatal(err)
					}
					occupied, err = parent.Lstat(target)
					return err
				case "replaced":
					if err := parent.Rename(stage, "renamed"); err != nil {
						t.Fatal(err)
					}
					return parent.Mkdir(stage, 0700)
				case "canceled":
					cancel()
				}
				return nil
			}
			err = publishPITRStage(ctx, parent, opened, target, receipt, contents, "clean", seal, authorize)
			if scenario == "unchanged" {
				got, readErr := parent.ReadFile(filepath.Join(target, receipt))
				if err != nil || readErr != nil || string(got) != string(contents) || authorizations != 2 {
					t.Fatalf("publication failed: %v, readback: %v", err, readErr)
				}
				return
			}
			if scenario == "revoked_during_seal" && !errors.Is(err, revoked) {
				t.Fatalf("expected final authorization rejection, got %v", err)
			}
			if err == nil {
				t.Fatal("unverified stage was published")
			}
			current, statErr := parent.Lstat(target)
			if scenario == "occupied" {
				if !errors.Is(err, os.ErrExist) || statErr != nil || occupied == nil || !os.SameFile(current, occupied) {
					t.Fatalf("target conflict did not preserve the directory: %v, stat: %v", err, statErr)
				}
			} else if !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("target appeared unexpectedly: %v", statErr)
			}
		})
	}
}
