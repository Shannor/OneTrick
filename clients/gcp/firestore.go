package gcp

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/option"
)

const defaultProjectID = "gruntt-destiny"

func CreateFirestore(ctx context.Context) *firestore.Client {
	client, err := NewFirestoreClient(
		ctx,
		os.Getenv("GCP_PROJECT_ID"),
		os.Getenv("FIRESTORE_DATABASE_ID"),
	)
	if err != nil {
		slog.Error("Failed to create Firestore client", "error", err)
		os.Exit(1)
	}
	return client
}

func NewFirestoreClient(ctx context.Context, projectID, databaseID string, opts ...option.ClientOption) (*firestore.Client, error) {
	projectID = normalizeProjectID(projectID)
	databaseID = normalizeDatabaseID(databaseID)

	emulatorHost := os.Getenv("FIRESTORE_EMULATOR_HOST")
	if emulatorHost != "" {
		slog.Info("Connecting to Firestore emulator", "host", emulatorHost, "projectId", projectID, "databaseId", databaseID)
	} else {
		slog.Info("Connecting to Google Cloud Firestore", "projectId", projectID, "databaseId", databaseID)
	}

	client, err := firestore.NewClientWithDatabase(ctx, projectID, databaseID, opts...)
	if err != nil {
		return nil, fmt.Errorf("create firestore client (project=%s, database=%s): %w", projectID, databaseID, err)
	}
	slog.Info("Successfully initialized Firestore client", "projectId", projectID, "databaseId", databaseID)
	return client, nil
}

func normalizeProjectID(projectID string) string {
	trimmed := strings.TrimSpace(projectID)
	if trimmed == "" {
		return defaultProjectID
	}
	return trimmed
}

func normalizeDatabaseID(databaseID string) string {
	trimmed := strings.TrimSpace(databaseID)
	if trimmed == "" {
		return firestore.DefaultDatabaseID
	}
	return trimmed
}
