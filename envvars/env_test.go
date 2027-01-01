package envvars

import (
	"os"
	"reflect"
	"testing"
	"time"
)

func TestGetEvn(t *testing.T) {
	// Backup and defer restore of environment variables
	backup := os.Environ()
	defer func() {
		os.Clearenv()
		for _, env := range backup {
			pair := splitEnv(env)
			os.Setenv(pair[0], pair[1])
		}
	}()

	t.Run("production configuration defaults similarity v2 on", func(t *testing.T) {
		os.Clearenv()
		os.Setenv(D2ApiKey, "test_api_key")
		os.Setenv(D2ClientID, "test_client_id")
		os.Setenv(D2ClientSecret, "test_client_secret")
		os.Setenv(Environment, "production")
		os.Setenv(GCPProjectID, "custom-project")
		os.Setenv(FirestoreDatabaseID, "sbx-ot-75")
		os.Setenv(ManifestDatabaseID, "(default)")

		expected := Env{
			ApiKey:              "test_api_key",
			Environment:         ProductionEnv,
			D2ClientID:          "test_client_id",
			D2ClientSecret:      "test_client_secret",
			GCPProjectID:        "custom-project",
			FirestoreDatabaseID: "sbx-ot-75",
			ManifestDatabaseID:  "(default)",
			SnapshotMetrics:     SnapshotMetrics{DisableReads: true},
			TelemetryCacheTTL:   DefaultTelemetryCacheTTL,
			EnableSimilarityV2:  true,
		}

		if got := GetEvn(); !reflect.DeepEqual(got, expected) {
			t.Errorf("GetEvn() = %v, want %v", got, expected)
		}
	})

	t.Run("environment and firestore databases default cleanly", func(t *testing.T) {
		os.Clearenv()
		os.Setenv(D2ApiKey, "test_api_key")
		os.Setenv(D2ClientID, "test_client_id")
		os.Setenv(D2ClientSecret, "test_client_secret")

		got := GetEvn()
		if got.Environment != DevEnv {
			t.Errorf("Expected environment to default to dev, got %s", got.Environment)
		}
		if got.GCPProjectID != DefaultGCPProjectID {
			t.Errorf("Expected GCPProjectID to default to %s, got %s", DefaultGCPProjectID, got.GCPProjectID)
		}
		if got.FirestoreDatabaseID != DefaultFirestoreDatabaseID {
			t.Errorf("Expected FirestoreDatabaseID to default to %s, got %s", DefaultFirestoreDatabaseID, got.FirestoreDatabaseID)
		}
		if got.ManifestDatabaseID != DefaultFirestoreDatabaseID {
			t.Errorf("Expected ManifestDatabaseID to default to %s, got %s", DefaultFirestoreDatabaseID, got.ManifestDatabaseID)
		}
	})

	t.Run("whitespace database env vars fall back to default", func(t *testing.T) {
		os.Clearenv()
		os.Setenv(D2ApiKey, "test_api_key")
		os.Setenv(D2ClientID, "test_client_id")
		os.Setenv(D2ClientSecret, "test_client_secret")
		os.Setenv(GCPProjectID, "   ")
		os.Setenv(FirestoreDatabaseID, "  ")
		os.Setenv(ManifestDatabaseID, "\t")

		got := GetEvn()
		if got.GCPProjectID != DefaultGCPProjectID {
			t.Errorf("Expected GCPProjectID to fall back to %s, got %q", DefaultGCPProjectID, got.GCPProjectID)
		}
		if got.FirestoreDatabaseID != DefaultFirestoreDatabaseID {
			t.Errorf("Expected FirestoreDatabaseID to fall back to %s, got %q", DefaultFirestoreDatabaseID, got.FirestoreDatabaseID)
		}
		if got.ManifestDatabaseID != DefaultFirestoreDatabaseID {
			t.Errorf("Expected ManifestDatabaseID to fall back to %s, got %q", DefaultFirestoreDatabaseID, got.ManifestDatabaseID)
		}
	})
}

func TestPreviewFixtures(t *testing.T) {
	t.Setenv(D2ApiKey, "test")
	t.Setenv(D2ClientID, "test")
	t.Setenv(D2ClientSecret, "test")

	for _, tt := range []struct {
		name, environment, database string
		want                        bool
	}{
		{name: "standing sandbox", environment: "dev", database: "sandbox", want: true},
		{name: "branch sandbox", environment: "dev", database: " sbx-ot-81 ", want: true},
		{name: "default database", environment: "dev"},
		{name: "production mode", environment: "production", database: "sbx-ot-81"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(Environment, tt.environment)
			t.Setenv(FirestoreDatabaseID, tt.database)
			if got := GetEvn().PreviewFixtures; got != tt.want {
				t.Fatalf("PreviewFixtures = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestSnapshotMetricsRolloutSettings(t *testing.T) {
	t.Setenv(D2ApiKey, "test")
	t.Setenv(D2ClientID, "test")
	t.Setenv(D2ClientSecret, "test")
	t.Setenv(Environment, string(DevEnv))
	t.Setenv(SnapshotMetricsEpoch, " v2 ")

	for _, tt := range []struct {
		name, service, reads string
		disableReads         bool
	}{
		{name: "local default"},
		{name: "Cloud Run default", service: "onetrick", disableReads: true},
		{name: "Cloud Run opted in", service: "onetrick", reads: "true"},
		{name: "local disabled", reads: "false", disableReads: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("K_SERVICE", tt.service)
			t.Setenv(SnapshotMetricsReads, tt.reads)
			want := SnapshotMetrics{Epoch: "v2", DisableReads: tt.disableReads}
			if got := GetEvn().SnapshotMetrics; got != want {
				t.Fatalf("snapshot metrics settings = %+v, want %+v", got, want)
			}
		})
	}
}

func TestTelemetryCacheTTLSettings(t *testing.T) {
	t.Setenv(D2ApiKey, "test")
	t.Setenv(D2ClientID, "test")
	t.Setenv(D2ClientSecret, "test")

	for _, tt := range []struct {
		name string
		raw  string
		want time.Duration
	}{
		{name: "unset defaults to 60s", raw: "", want: DefaultTelemetryCacheTTL},
		{name: "zero disables cache", raw: "0", want: 0},
		{name: "zero duration disables cache", raw: "0s", want: 0},
		{name: "explicit duration", raw: "2m30s", want: 150 * time.Second},
		{name: "negative falls back to default", raw: "-5s", want: DefaultTelemetryCacheTTL},
		{name: "invalid falls back to default", raw: "not-a-duration", want: DefaultTelemetryCacheTTL},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(TelemetryCacheTTL, tt.raw)
			if got := GetEvn().TelemetryCacheTTL; got != tt.want {
				t.Fatalf("TelemetryCacheTTL = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEnableSimilarityV2Settings(t *testing.T) {
	t.Setenv(D2ApiKey, "test")
	t.Setenv(D2ClientID, "test")
	t.Setenv(D2ClientSecret, "test")

	for _, tt := range []struct {
		name string
		raw  string
		want bool
	}{
		{name: "empty defaults to true", raw: "", want: true},
		{name: "whitespace defaults to true", raw: " \t", want: true},
		{name: "false disables v2", raw: "false", want: false},
		{name: "trimmed false disables v2", raw: " false ", want: false},
		{name: "true enables v2", raw: "true", want: true},
		{name: "trimmed true enables v2", raw: " true ", want: true},
		{name: "non-true stays false", raw: "1", want: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(EnableSimilarityV2, tt.raw)
			if got := GetEvn().EnableSimilarityV2; got != tt.want {
				t.Fatalf("EnableSimilarityV2 = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIsProd(t *testing.T) {
	tests := []struct {
		name string
		env  Env
		want bool
	}{
		{"production env", Env{Environment: ProductionEnv}, true},
		{"dev env", Env{Environment: DevEnv}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsProd(tt.env); got != tt.want {
				t.Errorf("IsProd() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIsDev(t *testing.T) {
	tests := []struct {
		name string
		env  Env
		want bool
	}{
		{"production env", Env{Environment: ProductionEnv}, false},
		{"dev env", Env{Environment: DevEnv}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsDev(tt.env); got != tt.want {
				t.Errorf("IsDev() = %v, want %v", got, tt.want)
			}
		})
	}
}

func splitEnv(env string) []string {
	var s []string
	for i := 0; i < len(env); i++ {
		if env[i] == '=' {
			s = append(s, env[:i])
			s = append(s, env[i+1:])
			return s
		}
	}
	// Return slice with empty strings if no '=' is found
	return []string{"", ""}
}
