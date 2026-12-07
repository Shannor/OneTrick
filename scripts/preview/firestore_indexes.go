package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	firestoreIndexConfigPath = "firestore.indexes.json"
	firestoreIndexTimeout    = 15 * time.Minute
	firestoreIndexPoll       = 10 * time.Second
)

type firestoreIndexField struct {
	FieldPath   string `json:"fieldPath"`
	Order       string `json:"order,omitempty"`
	ArrayConfig string `json:"arrayConfig,omitempty"`
}

type firestoreIndex struct {
	CollectionGroup string                `json:"collectionGroup,omitempty"`
	QueryScope      string                `json:"queryScope"`
	APIScope        string                `json:"apiScope,omitempty"`
	Fields          []firestoreIndexField `json:"fields"`
	Name            string                `json:"name,omitempty"`
	State           string                `json:"state,omitempty"`
}

func waitForFirestoreIndexes(ctx context.Context, runner commandRunner, projectID, databaseID string) error {
	data, err := os.ReadFile(firestoreIndexConfigPath)
	if err != nil {
		return err
	}
	var config struct {
		Indexes []firestoreIndex `json:"indexes"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return fmt.Errorf("parse %s: %w", firestoreIndexConfigPath, err)
	}
	ctx, cancel := context.WithTimeout(ctx, firestoreIndexTimeout)
	defer cancel()
	return pollFirestoreIndexes(ctx, runner, projectID, databaseID, config.Indexes, firestoreIndexPoll)
}

func pollFirestoreIndexes(ctx context.Context, runner commandRunner, projectID, databaseID string, required []firestoreIndex, interval time.Duration) error {
	if len(required) == 0 {
		return nil
	}
	ticks := time.Tick(interval)
	databasePath := fmt.Sprintf("projects/%s/databases/%s", projectID, databaseID)
	var pending []string
	for ctx.Err() == nil {
		output, err := runner.Run(ctx, "gcloud", "firestore", "indexes", "composite", "list", "--database="+databaseID, "--project="+projectID, "--format=json")
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			return err
		}
		var indexes []firestoreIndex
		if err := json.Unmarshal(output, &indexes); err != nil {
			return fmt.Errorf("parse Firestore indexes for %s: %w", databasePath, err)
		}
		pending, err = pendingFirestoreIndexes(databasePath, required, indexes)
		if err != nil || len(pending) == 0 {
			return err
		}

		select {
		case <-ctx.Done():
		case <-ticks:
		}
	}
	return fmt.Errorf("waiting for Firestore indexes in %s (pending: %s): %w", databasePath, strings.Join(pending, ", "), ctx.Err())
}

func pendingFirestoreIndexes(databasePath string, required, indexes []firestoreIndex) ([]string, error) {
	var pending []string
	for _, want := range required {
		prefix := databasePath + "/collectionGroups/" + want.CollectionGroup + "/indexes/"
		state := "missing"
		for _, got := range indexes {
			if !strings.HasPrefix(got.Name, prefix) || !want.matches(got) {
				continue
			}
			state = got.State
			if state == "NEEDS_REPAIR" {
				return nil, fmt.Errorf("Firestore index %s needs repair", got.Name)
			}
			if state == "READY" {
				break
			}
		}
		if state != "READY" {
			pending = append(pending, fmt.Sprintf("%s %v (%s)", want.CollectionGroup, want.Fields, state))
		}
	}
	return pending, nil
}

func (index firestoreIndex) matches(actual firestoreIndex) bool {
	if index.QueryScope != actual.QueryScope || cmp.Or(index.APIScope, "ANY_API") != cmp.Or(actual.APIScope, "ANY_API") {
		return false
	}
	if slices.Equal(index.Fields, actual.Fields) {
		return true
	}
	// Firestore appends a document-name tie breaker if the config omits it.
	count := len(index.Fields)
	if count == 0 || index.Fields[count-1].FieldPath == "__name__" || len(actual.Fields) != count+1 {
		return false
	}
	documentName := firestoreIndexField{FieldPath: "__name__", Order: cmp.Or(index.Fields[count-1].Order, "ASCENDING")}
	return actual.Fields[count] == documentName && slices.Equal(index.Fields, actual.Fields[:count])
}
