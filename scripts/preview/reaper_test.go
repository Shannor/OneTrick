package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"oneTrick/set"
)

func TestReaperReportsOnlyOldInactivePreviewGroups(t *testing.T) {
	const project = "preview-project"
	const region = "us-central1"
	old, recent := "2026-12-01T00:00:00Z", "2026-12-08T00:00:00Z"
	now, err := time.Parse(time.RFC3339, "2026-12-09T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	names := func(branch string) previewNames {
		t.Helper()
		result, err := namesForBranch(branch)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	stale, active, fresh := names("stale"), names("active"), names("fresh")
	unknown, standalone := names("unknown"), names("standalone")
	protected, updated, missingRevision, cutoff := names("shared-seed"), names("updated"), names("missing-revision"), names("cutoff")
	service := func(name, account string) string {
		return fmt.Sprintf(`{"metadata":{"name":%q},"spec":{"template":{"spec":{"serviceAccountName":%q}}},"status":{"latestCreatedRevisionName":%q}}`,
			name, account+"@"+project+".iam.gserviceaccount.com", name+"-00001")
	}
	revision := func(name, timestamp string) string {
		return fmt.Sprintf(`{"metadata":{"name":%q,"creationTimestamp":%q}}`, name+"-00001", timestamp)
	}
	db := func(id, updateTime string) string {
		path := "projects/" + project + "/databases/" + id
		return fmt.Sprintf(`{"name":%q,"uid":"sandbox-uid","type":"FIRESTORE_NATIVE","locationId":%q,"createTime":%q,"updateTime":%q}`,
			path, region, old, updateTime)
	}
	freshUI := "onetrickui-" + fresh.slug
	services := []string{
		service(stale.serviceName, stale.runtimeAccountID),
		service(active.serviceName, active.runtimeAccountID),
		service(fresh.serviceName, fresh.runtimeAccountID),
		service(freshUI, "otpui-"+strings.TrimPrefix(fresh.runtimeAccountID, "otp-")),
		service(unknown.serviceName, stale.runtimeAccountID),
		service(missingRevision.serviceName, missingRevision.runtimeAccountID),
		`{"metadata":{"name":"onetrick-sandbox"}}`,
	}
	revisions := []string{
		revision(stale.serviceName, old), revision(fresh.serviceName, old), revision(freshUI, recent),
	}
	databases := []string{
		db(stale.databaseID, old), db(active.databaseID, old), db(fresh.databaseID, old),
		db(unknown.databaseID, old), db(standalone.databaseID, old),
		db(protected.databaseID, old), db(updated.databaseID, recent),
		db(cutoff.databaseID, now.Add(-orphanAge).Format(time.RFC3339)), db("(default)", old),
	}
	var commands []string
	runner := cleanupRunner(func(command string) ([]byte, error) {
		commands = append(commands, command)
		switch {
		case strings.HasPrefix(command, "gcloud run services list "):
			return []byte("[" + strings.Join(services, ",") + "]"), nil
		case strings.HasPrefix(command, "gcloud firestore databases list "):
			return []byte("[" + strings.Join(databases, ",") + "]"), nil
		case strings.HasPrefix(command, "gcloud run revisions list "):
			return []byte("[" + strings.Join(revisions, ",") + "]"), nil
		default:
			t.Fatalf("unexpected command %s", command)
			return nil, nil
		}
	})
	groups, err := inventoryPreviews(t.Context(), runner, project, region,
		set.FromSlice([]string{active.slug}), set.FromSlice([]string{protected.databaseID}))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{stale.slug, standalone.slug}
	slices.Sort(want)
	if got := stalePreviewSlugs(groups, now); !slices.Equal(got, want) {
		t.Fatalf("stale groups = %v, want %v", got, want)
	}
	if _, exists := groups[active.slug]; exists {
		t.Fatal("active preview must not be included in the inventory")
	}
	if !groups[unknown.slug].unknown || !groups[protected.slug].unknown || !groups[missingRevision.slug].unknown {
		t.Fatal("unknown ownership, a shared database, or unknown age must keep the entire group")
	}
	if len(commands) != 3 {
		t.Fatalf("expected three inventory reads, got %v", commands)
	}
}

func TestReaperRejectsMissingInventory(t *testing.T) {
	runner := cleanupRunner(func(string) ([]byte, error) { return []byte("null"), nil })
	_, err := inventoryPreviews(t.Context(), runner, "preview-project", "us-central1", set.New[string](), set.New[string]())
	if err == nil {
		t.Fatal("missing inventory must fail the report")
	}
}
