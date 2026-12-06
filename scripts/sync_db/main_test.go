package main

import (
	"strings"
	"testing"
)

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
