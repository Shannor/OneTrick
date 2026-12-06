package gcp

import (
	"context"
	"testing"

	"cloud.google.com/go/firestore"
)

func TestNormalizeProjectID(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty defaults to gruntt-destiny", input: "", want: defaultProjectID},
		{name: "whitespace defaults to gruntt-destiny", input: "   ", want: defaultProjectID},
		{name: "trims surrounding whitespace", input: " my-project ", want: "my-project"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeProjectID(tt.input); got != tt.want {
				t.Errorf("normalizeProjectID(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestNormalizeDatabaseID(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty defaults to (default)", input: "", want: firestore.DefaultDatabaseID},
		{name: "whitespace defaults to (default)", input: "\t ", want: firestore.DefaultDatabaseID},
		{name: "named sandbox db preserved", input: " sbx-ot-75 ", want: "sbx-ot-75"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeDatabaseID(tt.input); got != tt.want {
				t.Errorf("normalizeDatabaseID(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestNewFirestoreClient_EmulatorRespectsDatabaseID(t *testing.T) {
	t.Setenv("FIRESTORE_EMULATOR_HOST", "localhost:8081")

	ctx := context.Background()

	defaultClient, err := NewFirestoreClient(ctx, "", "")
	if err != nil {
		t.Fatalf("NewFirestoreClient(default) failed: %v", err)
	}
	defer defaultClient.Close()

	namedClient, err := NewFirestoreClient(ctx, "gruntt-destiny", "sbx-ot-75")
	if err != nil {
		t.Fatalf("NewFirestoreClient(named) failed: %v", err)
	}
	defer namedClient.Close()

	wantDefaultPath := "projects/gruntt-destiny/databases/(default)/documents/sessions/s1"
	if got := defaultClient.Collection("sessions").Doc("s1").Path; got != wantDefaultPath {
		t.Errorf("default doc path = %q, want %q", got, wantDefaultPath)
	}

	wantNamedPath := "projects/gruntt-destiny/databases/sbx-ot-75/documents/sessions/s1"
	if got := namedClient.Collection("sessions").Doc("s1").Path; got != wantNamedPath {
		t.Errorf("named doc path = %q, want %q", got, wantNamedPath)
	}
}
