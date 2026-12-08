package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

type cleanupRunner func(string) ([]byte, error)

func (run cleanupRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	return run(name + " " + strings.Join(args, " "))
}

func TestCleanupTargetsOnlyUnusedBranchResources(t *testing.T) {
	names, err := namesForBranch("feat/ot-77")
	if err != nil {
		t.Fatal(err)
	}
	const project = "preview-project"
	const domain = "@" + project + ".iam.gserviceaccount.com"
	ui := "onetrickui-" + names.slug
	uiAccount := "otpui-" + strings.TrimPrefix(names.runtimeAccountID, "otp-") + domain
	service := func(name, account string) string {
		return fmt.Sprintf(`{"metadata":{"name":%q},"spec":{"template":{"spec":{"serviceAccountName":%q}}}}`, name, account)
	}
	before := "[" + strings.Join([]string{
		service("onetrick-sandbox", "baseline"+domain),
		service(names.serviceName, names.runtimeAccountID+domain),
		service(ui, uiAccount),
	}, ",") + "]"
	after := "[" + service("onetrick-sandbox", "baseline"+domain) + "]"
	databaseName := "projects/" + project + "/databases/" + names.databaseID
	database := func(uid, etag, protection string) string {
		return fmt.Sprintf(`{"name":%q,"uid":%q,"etag":%q,"type":"FIRESTORE_NATIVE","deleteProtectionState":%q}`,
			databaseName, uid, etag, protection)
	}
	listedDB := database("sandbox-uid", "etag-before", deleteProtectionEnabled)

	for _, test := range []struct {
		name           string
		apply          bool
		servicesBefore string
		servicesAfter  string
		failCommand    string
		afterUpdateUID string
		wantError      string
		wantMutations  []string
	}{
		{
			name: "plan only", servicesBefore: before,
		},
		{
			name: "UI then backend and Firestore", apply: true,
			servicesBefore: before, servicesAfter: after,
			wantMutations: []string{"delete " + ui, "delete " + names.serviceName, "disable protection", "delete database"},
		},
		{
			name: "retry after services were already deleted", apply: true,
			servicesBefore: after, servicesAfter: after,
			wantMutations: []string{"disable protection", "delete database"},
		},
		{
			name: "wrong account", apply: true,
			servicesBefore: strings.Replace(before, uiAccount, "unexpected"+domain, 1),
			wantError:      "does not use its branch runtime account",
		},
		{
			name: "UI delete failure leaves backend and database", apply: true, servicesBefore: before,
			failCommand: "delete " + ui, wantError: "remove preview service",
			wantMutations: []string{"delete " + ui},
		},
		{
			name: "recreated service blocks database removal", apply: true,
			servicesBefore: before, servicesAfter: before, wantError: "still exists",
			wantMutations: []string{"delete " + ui, "delete " + names.serviceName},
		},
		{
			name: "recreated database blocks delete", apply: true,
			servicesBefore: after, servicesAfter: after, afterUpdateUID: "different-uid",
			wantError: "expected the same unprotected", wantMutations: []string{"disable protection"},
		},
		{
			name: "failed delete restores protection", apply: true, servicesBefore: after, servicesAfter: after,
			failCommand: "delete database", wantError: "remove sandbox database",
			wantMutations: []string{"disable protection", "delete database", "restore protection"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var mutations []string
			listedServices := false
			runner := cleanupRunner(func(command string) ([]byte, error) {
				mutation := ""
				switch {
				case strings.HasPrefix(command, "gcloud run services list "):
					if listedServices {
						return []byte(test.servicesAfter), nil
					}
					listedServices = true
					return []byte(test.servicesBefore), nil
				case strings.HasPrefix(command, "gcloud firestore databases list "):
					return []byte(`[{"name":"projects/preview-project/databases/(default)"},` + listedDB + "]"), nil
				case strings.HasPrefix(command, "gcloud firestore databases describe "):
					uid := "sandbox-uid"
					if test.afterUpdateUID != "" {
						uid = test.afterUpdateUID
					}
					return []byte(database(uid, "etag-after", deleteProtectionDisabled)), nil
				case strings.HasPrefix(command, "gcloud run services delete "):
					mutation = "delete " + strings.Fields(command)[4]
				case strings.Contains(command, "--no-delete-protection"):
					mutation = "disable protection"
				case strings.Contains(command, "--delete-protection"):
					mutation = "restore protection"
				case strings.HasPrefix(command, "gcloud firestore databases delete "):
					if !strings.Contains(command, "--etag=etag-after") {
						t.Fatalf("database delete must use current etag: %s", command)
					}
					mutation = "delete database"
				default:
					t.Fatalf("unexpected command: %s", command)
				}
				if strings.Contains(command, "firestore") && !strings.Contains(command, "--database="+names.databaseID+" ") {
					t.Fatalf("mutation must target only the branch database: %s", command)
				}
				mutations = append(mutations, mutation)
				if mutation == test.failCommand {
					return nil, errors.New("mock cloud failure")
				}
				return nil, nil
			})
			err := cleanupPreview(t.Context(), runner, cleanupConfig{projectID: project, region: "us-central1", apply: test.apply}, names)
			if test.wantError == "" && err != nil || test.wantError != "" && (err == nil || !strings.Contains(err.Error(), test.wantError)) {
				t.Fatalf("cleanup error = %v, want %q", err, test.wantError)
			}
			if !slices.Equal(mutations, test.wantMutations) {
				t.Fatalf("mutations = %q, want %q", mutations, test.wantMutations)
			}
		})
	}
}
