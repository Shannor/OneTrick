package main

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"cloud.google.com/go/firestore"
)

func TestSelectSyncCollectionsExcludesRollups(t *testing.T) {
	candidates := []string{"snapshots", "characterSnapshotMetrics", "d2Activities", "aggregates"}
	for _, tt := range []struct {
		skipManifest bool
		want         []string
	}{
		{false, []string{"snapshots", "d2Activities", "aggregates"}},
		{true, []string{"snapshots", "aggregates"}},
	} {
		if got := selectSyncCollections(candidates, tt.skipManifest); !slices.Equal(got, tt.want) {
			t.Errorf("selectSyncCollections with skipManifest=%t returned %v, want %v", tt.skipManifest, got, tt.want)
		}
	}
}

func TestResolveSyncConfig(t *testing.T) {
	tests := []struct {
		name           string
		opts           syncOptions
		wantCloud      bool
		wantTargetProj string
		wantTargetDB   string
		wantEmulator   string
		wantErrSubstr  string
	}{
		{
			name: "default local emulator mode",
			opts: syncOptions{
				sourceProject: "gruntt-destiny",
				emulatorHost:  "localhost:8081",
			},
			wantCloud:      false,
			wantTargetProj: "gruntt-destiny",
			wantEmulator:   "localhost:8081",
		},
		{
			name: "cloud named database with default emulator flag untouched",
			opts: syncOptions{
				sourceProject:    "gruntt-destiny",
				targetDB:         "sbx-test",
				targetDBExplicit: true,
				emulatorHost:     "localhost:8081",
				emulatorExplicit: false,
			},
			wantCloud:      true,
			wantTargetProj: "gruntt-destiny",
			wantTargetDB:   "sbx-test",
		},
		{
			name: "cloud named database with explicit empty emulator flag",
			opts: syncOptions{
				sourceProject:    "gruntt-destiny",
				targetDB:         "sandbox",
				targetDBExplicit: true,
				emulatorHost:     "",
				emulatorExplicit: true,
			},
			wantCloud:      true,
			wantTargetProj: "gruntt-destiny",
			wantTargetDB:   "sandbox",
		},
		{
			name: "rejects mutually exclusive target-db and explicit emulator",
			opts: syncOptions{
				sourceProject:    "gruntt-destiny",
				targetDB:         "sbx-test",
				targetDBExplicit: true,
				emulatorHost:     "localhost:8081",
				emulatorExplicit: true,
			},
			wantErrSubstr: "mutually exclusive",
		},
		{
			name: "hard guard refuses overwriting (default) in gruntt-destiny",
			opts: syncOptions{
				sourceProject:    "gruntt-destiny",
				targetDB:         "(default)",
				targetDBExplicit: true,
				emulatorHost:     "localhost:8081",
			},
			wantErrSubstr: "protected database",
		},
		{
			name: "hard guard refuses overwriting (DEFAULT) case-insensitively in gruntt-destiny",
			opts: syncOptions{
				sourceProject:    "gruntt-destiny",
				targetProject:    "gruntt-destiny",
				targetDB:         " (DEFAULT) ",
				targetDBExplicit: true,
			},
			wantErrSubstr: "protected database",
		},
		{
			name: "hard guard refuses empty explicit target-db",
			opts: syncOptions{
				sourceProject:    "gruntt-destiny",
				targetDB:         "   ",
				targetDBExplicit: true,
			},
			wantErrSubstr: "cannot be empty",
		},
		{
			name: "refuses syncing named database onto itself",
			opts: syncOptions{
				sourceProject:    "gruntt-destiny",
				sourceDB:         "sandbox",
				targetProject:    "gruntt-destiny",
				targetDB:         "sandbox",
				targetDBExplicit: true,
			},
			wantErrSubstr: "onto itself",
		},
		{
			name: "allows targeting (default) in a separate non-prod project",
			opts: syncOptions{
				sourceProject:    "gruntt-destiny",
				targetProject:    "staging-project",
				targetDB:         "(default)",
				targetDBExplicit: true,
			},
			wantCloud:      true,
			wantTargetProj: "staging-project",
			wantTargetDB:   "(default)",
		},
		{
			name: "rejects missing both emulator and target-db",
			opts: syncOptions{
				sourceProject:    "gruntt-destiny",
				emulatorHost:     "",
				emulatorExplicit: true,
			},
			wantErrSubstr: "either -emulator or -target-db",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveSyncConfig(tt.opts)
			if tt.wantErrSubstr != "" {
				if err == nil {
					t.Fatalf("resolveSyncConfig() succeeded with %+v, want error containing %q", got, tt.wantErrSubstr)
				}
				if !strings.Contains(err.Error(), tt.wantErrSubstr) {
					t.Fatalf("resolveSyncConfig() error = %q, want substring %q", err.Error(), tt.wantErrSubstr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveSyncConfig() unexpected error: %v", err)
			}
			if got.useCloudTarget != tt.wantCloud {
				t.Errorf("useCloudTarget = %v, want %v", got.useCloudTarget, tt.wantCloud)
			}
			if got.targetProject != tt.wantTargetProj {
				t.Errorf("targetProject = %q, want %q", got.targetProject, tt.wantTargetProj)
			}
			if got.targetDB != tt.wantTargetDB {
				t.Errorf("targetDB = %q, want %q", got.targetDB, tt.wantTargetDB)
			}
			if got.emulatorHost != tt.wantEmulator {
				t.Errorf("emulatorHost = %q, want %q", got.emulatorHost, tt.wantEmulator)
			}
		})
	}
}

func TestWithEmulatorHost(t *testing.T) {
	t.Run("overrides existing env var and restores original", func(t *testing.T) {
		t.Setenv("FIRESTORE_EMULATOR_HOST", "localhost:8081")

		var inside string
		if err := withEmulatorHost("localhost:9090", func() error {
			inside = os.Getenv("FIRESTORE_EMULATOR_HOST")
			return nil
		}); err != nil {
			t.Fatalf("withEmulatorHost() returned error: %v", err)
		}

		if inside != "localhost:9090" {
			t.Errorf("inside FIRESTORE_EMULATOR_HOST = %q, want %q", inside, "localhost:9090")
		}
		if got := os.Getenv("FIRESTORE_EMULATOR_HOST"); got != "localhost:8081" {
			t.Errorf("restored FIRESTORE_EMULATOR_HOST = %q, want %q", got, "localhost:8081")
		}
	})

	t.Run("unsets existing env var and restores original", func(t *testing.T) {
		t.Setenv("FIRESTORE_EMULATOR_HOST", "localhost:8081")

		var existed bool
		if err := withEmulatorHost("", func() error {
			_, existed = os.LookupEnv("FIRESTORE_EMULATOR_HOST")
			return nil
		}); err != nil {
			t.Fatalf("withEmulatorHost() returned error: %v", err)
		}

		if existed {
			t.Errorf("expected FIRESTORE_EMULATOR_HOST to be unset inside callback")
		}
		if got := os.Getenv("FIRESTORE_EMULATOR_HOST"); got != "localhost:8081" {
			t.Errorf("restored FIRESTORE_EMULATOR_HOST = %q, want %q", got, "localhost:8081")
		}
	})

	t.Run("restores unset state when originally unset", func(t *testing.T) {
		t.Setenv("FIRESTORE_EMULATOR_HOST", "temp")
		_ = os.Unsetenv("FIRESTORE_EMULATOR_HOST")

		if err := withEmulatorHost("localhost:9090", func() error {
			if got := os.Getenv("FIRESTORE_EMULATOR_HOST"); got != "localhost:9090" {
				t.Errorf("inside FIRESTORE_EMULATOR_HOST = %q, want %q", got, "localhost:9090")
			}
			return nil
		}); err != nil {
			t.Fatalf("withEmulatorHost() returned error: %v", err)
		}

		if val, exists := os.LookupEnv("FIRESTORE_EMULATOR_HOST"); exists {
			t.Errorf("expected FIRESTORE_EMULATOR_HOST to remain unset, got %q", val)
		}
	})
}

func TestCopyCollection_PropagatesReadError(t *testing.T) {
	t.Setenv("FIRESTORE_EMULATOR_HOST", "127.0.0.1:1")

	client, err := firestore.NewClient(context.Background(), "gruntt-destiny")
	if err != nil {
		t.Fatalf("firestore.NewClient() failed: %v", err)
	}
	defer client.Close()

	for _, colName := range []string{"sessions", "snapshots"} {
		t.Run(colName, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			tasks := make(chan docTask, 1)
			count, err := copyCollection(ctx, client.Collection(colName), client.Collection(colName), 10, 4, tasks)
			if err == nil {
				t.Fatalf("copyCollection(%s) returned nil error on canceled context, want error", colName)
			}
			if count != 0 {
				t.Errorf("copyCollection(%s) count = %d, want 0", colName, count)
			}
		})
	}
}

func TestDefaultCollections(t *testing.T) {
	if !slices.Contains(defaultCollections, "crucibleMaps") {
		t.Errorf("expected defaultCollections to contain crucibleMaps")
	}
	if slices.Contains(defaultCollections, "fireteamSessions") {
		t.Errorf("did not expect defaultCollections to contain fireteamSessions")
	}
}

func TestSeedMarkerValidation(t *testing.T) {
	marker := &seedMarker{
		sourceProject: "fixture-project",
		sourceDB:      "curated-fixtures",
		version:       "fixture-set-1",
	}
	for _, state := range []string{"running", "complete"} {
		got, err := marker.validate(marker.data(state), false)
		if err != nil || got != state {
			t.Errorf("validate(%q) = (%q, %v), want (%q, nil)", state, got, err, state)
		}
	}

	wrongSource := marker.data("complete")
	wrongSource["sourceDatabase"] = "production"
	if _, err := marker.validate(wrongSource, false); err == nil {
		t.Error("validate() accepted a marker from a different source database")
	}
	if _, err := marker.validate(marker.data("unknown"), true); err == nil {
		t.Error("validate() accepted an unknown marker state")
	}
}

func TestRetainCompletedSandboxSeed(t *testing.T) {
	old := &seedMarker{sourceProject: "old-project", sourceDB: "preview-fixtures", version: "preview-fixtures-v1"}
	current := &seedMarker{sourceProject: "new-project", sourceDB: "preview-fixtures-v2", version: "preview-fixtures-v2"}

	if state, err := current.validate(old.data("complete"), true); err != nil || state != "complete" {
		t.Fatalf("validate() = (%q, %v), want completed prior seed", state, err)
	}
	if _, err := current.validate(old.data("running"), true); err == nil {
		t.Fatal("validate() accepted an unfinished seed from a different source")
	}
	incomplete := old.data("complete")
	delete(incomplete, "version")
	if _, err := current.validate(incomplete, true); err == nil {
		t.Fatal("validate() accepted a completed seed with missing version metadata")
	}
}
