package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestNamesForBranch(t *testing.T) {
	first, err := namesForBranch("feature/OT-123-new-firestore")
	if err != nil {
		t.Fatal(err)
	}
	second, err := namesForBranch("feature/ot-123-new-firestore")
	if err != nil {
		t.Fatal(err)
	}
	if first.slug == second.slug {
		t.Fatal("case-distinct branch names must not collide")
	}
	if len(first.databaseID) > 63 || len(first.serviceName) > 49 {
		t.Fatalf("generated names exceed resource limits: %#v", first)
	}
	longNames, err := namesForBranch("feature/" + strings.Repeat("long-branch-name-", 20))
	if err != nil {
		t.Fatal(err)
	}
	if len(longNames.databaseID) > 63 || len(longNames.serviceName) > 49 {
		t.Fatalf("long branch generated names exceed resource limits: %#v", longNames)
	}
	if !strings.HasPrefix(first.databaseID, "sbx-") || !strings.HasPrefix(first.serviceName, "onetrick-") {
		t.Fatalf("unexpected resource prefixes: %#v", first)
	}
	for _, char := range first.databaseID {
		if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-') {
			t.Fatalf("database ID contains invalid character %q: %s", char, first.databaseID)
		}
	}
}

func TestNamesForBranchRejectsInvalidRefs(t *testing.T) {
	for _, branch := range []string{"", "-main", "feature//broken", "feature/../main", "feature/name.lock", "feature/name?value"} {
		t.Run(branch, func(t *testing.T) {
			if _, err := namesForBranch(branch); err == nil {
				t.Fatalf("namesForBranch(%q) unexpectedly succeeded", branch)
			}
		})
	}
}

func TestDatabaseExists(t *testing.T) {
	got, err := databaseExists([]byte(`[{"name":"projects/preview/databases/(default)"},{"name":"projects/preview/databases/sbx-demo"}]`), "sbx-demo")
	if err != nil || !got {
		t.Fatalf("databaseExists() = (%t, %v), want (true, nil)", got, err)
	}
	got, err = databaseExists([]byte(`[{"name":"projects/preview/databases/(default)"}]`), "sbx-demo")
	if err != nil || got {
		t.Fatalf("databaseExists() = (%t, %v), want (false, nil)", got, err)
	}
	if _, err := databaseExists([]byte(`[{"name":"unexpected"}]`), "sbx-demo"); err == nil {
		t.Fatal("databaseExists() accepted a malformed resource name")
	}
}

func TestDeployCreatesNamedDBAndPrivateScaleToZeroService(t *testing.T) {
	config := validTestDeployConfig()
	names, err := validateDeployConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{databaseList: `[{"name":"projects/preview/databases/(default)"},{"name":"projects/preview/databases/shared-manifest"}]`}
	url, err := deploy(context.Background(), config, names, runner)
	if err != nil {
		t.Fatal(err)
	}
	if url != "https://onetrick-preview.run.app" {
		t.Fatalf("deploy() URL = %q", url)
	}
	if !runner.hasCall("gcloud", "firestore", "databases", "create") {
		t.Fatal("expected creation of a new named Firestore database")
	}
	if !runner.hasCallWith("--delete-protection") {
		t.Fatal("expected database deletion protection")
	}
	if !runner.hasCall("npx", "--yes", "firebase-tools", "deploy") {
		t.Fatal("expected named database rules and indexes deployment")
	}
	var firebaseConfigFile firebaseConfig
	if err := json.Unmarshal(runner.firebaseConfig, &firebaseConfigFile); err != nil {
		t.Fatalf("failed to parse generated Firebase config: %v", err)
	}
	if len(firebaseConfigFile.Firestore) != 1 || firebaseConfigFile.Firestore[0].Database != names.databaseID {
		t.Fatalf("Firebase config does not target only the branch database: %+v", firebaseConfigFile)
	}
	if firebaseConfigFile.Firestore[0].Rules != "firestore.rules" || firebaseConfigFile.Firestore[0].Indexes != "firestore.indexes.json" {
		t.Fatalf("Firebase config has unexpected rules/index paths: %+v", firebaseConfigFile.Firestore[0])
	}
	if !runner.hasCall("go", "run", "./scripts/sync_db/main.go") {
		t.Fatal("expected curated database seeding")
	}
	seedArgs := runner.findCall("go", "run", "./scripts/sync_db/main.go")
	if !slices.Contains(seedArgs, "-skip-manifest") || !slices.Contains(seedArgs, "-seed-marker="+seedMarkerPath) {
		t.Fatalf("seed command missing app-only or retry marker guards: %v", seedArgs)
	}
	if !runner.hasCallWith("--no-allow-unauthenticated") || !runner.hasCallWith("--min=0") || !runner.hasCallWith("--max=2") {
		t.Fatal("expected a private, scale-to-zero Cloud Run service with a bounded maximum")
	}
	if !runner.hasCallArgContaining("FIRESTORE_DATABASE_ID="+names.databaseID) || !runner.hasCallArgContaining("MANIFEST_DATABASE_ID=shared-manifest") {
		t.Fatal("expected separate sandbox and manifest database IDs")
	}
	for _, call := range runner.calls {
		for _, arg := range call.args {
			if strings.HasPrefix(arg, "--config=") {
				if _, err := os.Stat(strings.TrimPrefix(arg, "--config=")); !os.IsNotExist(err) {
					t.Fatalf("temporary Firebase config was not removed: %v", err)
				}
			}
		}
	}
}

func TestDeployReusesExistingNamedDBAndFailsClosedOnCreateFailure(t *testing.T) {
	config := validTestDeployConfig()
	names, err := validateDeployConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{databaseList: `[{"name":"projects/preview/databases/shared-manifest"},{"name":"projects/preview/databases/` + names.databaseID + `"}]`}
	if _, err := deploy(context.Background(), config, names, runner); err != nil {
		t.Fatal(err)
	}
	if runner.hasCall("gcloud", "firestore", "databases", "create") {
		t.Fatal("existing named database must not be recreated")
	}
	if !runner.hasCall("go", "run", "./scripts/sync_db/main.go") {
		t.Fatal("existing database must still run the marker-aware seeder for partial-seed retry")
	}

	failingRunner := &fakeRunner{
		databaseList: `[]`,
		failCommand:  "gcloud firestore databases create",
	}
	if _, err := deploy(context.Background(), config, names, failingRunner); err == nil {
		t.Fatal("deploy() unexpectedly succeeded after database creation failed")
	}
	if failingRunner.hasCall("gcloud", "run", "deploy") {
		t.Fatal("service deployment continued after database creation failed")
	}
}

func TestDeployRequiresExistingManifestDatabaseBeforePublishingImage(t *testing.T) {
	config := validTestDeployConfig()
	names, err := validateDeployConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{databaseList: `[{"name":"projects/preview/databases/(default)"}]`}
	if _, err := deploy(context.Background(), config, names, runner); err == nil {
		t.Fatal("deploy() unexpectedly succeeded without the shared manifest database")
	}
	if runner.hasCall("docker", "push") || runner.hasCall("gcloud", "firestore", "databases", "create") || runner.hasCall("gcloud", "run", "deploy") {
		t.Fatalf("deploy() performed side effects before verifying the manifest database: %+v", runner.calls)
	}
}

func TestValidateDeployConfig(t *testing.T) {
	for _, databaseID := range []string{"", "(default)", "sbx-shared-manifest"} {
		config := validTestDeployConfig()
		config.manifestDatabaseID = databaseID
		if _, err := validateDeployConfig(config); err == nil {
			t.Errorf("expected manifest database %q to be rejected", databaseID)
		}
	}
	config := validTestDeployConfig()
	config.seedProjectID = config.projectID
	config.seedDatabaseID = config.manifestDatabaseID
	if _, err := validateDeployConfig(config); err == nil {
		t.Error("expected in-project fixture database reuse as the manifest database to be rejected")
	}
	config = validTestDeployConfig()
	config.d2APIKeySecret = "secret,other=value"
	if _, err := validateDeployConfig(config); err == nil {
		t.Fatal("expected malformed Secret Manager ID to be rejected")
	}
	config = validTestDeployConfig()
	config.seedDatabaseID = "Curated-Fixtures"
	if _, err := validateDeployConfig(config); err == nil {
		t.Fatal("expected invalid Firestore database ID to be rejected")
	}
}

func validTestDeployConfig() deployConfig {
	return deployConfig{
		branch:                "feature/preview-test",
		imageTag:              strings.Repeat("a", 40),
		projectID:             "preview-project",
		region:                "us-central1",
		artifactRepository:    "previews",
		seedProjectID:         "preview-fixtures",
		seedDatabaseID:        "curated-fixtures",
		seedVersion:           "fixture-set-1",
		runtimeServiceAccount: "onetrick-preview@preview-project.iam.gserviceaccount.com",
		manifestDatabaseID:    "shared-manifest",
		d2APIKeySecret:        "preview-d2-api-key",
		d2ClientIDSecret:      "preview-d2-client-id",
		d2ClientSecretSecret:  "preview-d2-client-secret",
	}
}

type fakeRunner struct {
	calls          []fakeCall
	databaseList   string
	failCommand    string
	firebaseConfig []byte
}

type fakeCall struct {
	name string
	args []string
}

func (r *fakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	r.calls = append(r.calls, fakeCall{name: name, args: slices.Clone(args)})
	command := strings.Join(append([]string{name}, args...), " ")
	if r.failCommand != "" && strings.HasPrefix(command, r.failCommand) {
		return nil, errors.New("fake command failure")
	}
	if name == "gcloud" && slices.Contains(args, "--format=json") {
		return []byte(r.databaseList), nil
	}
	if name == "npx" && slices.Contains(args, "deploy") {
		for _, arg := range args {
			if strings.HasPrefix(arg, "--config=") {
				configPath := strings.TrimPrefix(arg, "--config=")
				config, err := os.ReadFile(configPath)
				if err != nil {
					return nil, err
				}
				r.firebaseConfig = config
			}
		}
	}
	if name == "gcloud" && slices.Contains(args, "describe") {
		return []byte("https://onetrick-preview.run.app\n"), nil
	}
	return nil, nil
}

func (r *fakeRunner) hasCall(prefix ...string) bool {
	return len(r.findCall(prefix...)) > 0
}

func (r *fakeRunner) findCall(prefix ...string) []string {
	for _, call := range r.calls {
		parts := append([]string{call.name}, call.args...)
		if len(parts) < len(prefix) {
			continue
		}
		matches := true
		for i, expected := range prefix {
			if parts[i] != expected {
				matches = false
				break
			}
		}
		if matches {
			return slices.Clone(call.args)
		}
	}
	return nil
}

func (r *fakeRunner) hasCallWith(arg string) bool {
	for _, call := range r.calls {
		if slices.Contains(call.args, arg) {
			return true
		}
	}
	return false
}

func (r *fakeRunner) hasCallArgContaining(value string) bool {
	for _, call := range r.calls {
		for _, arg := range call.args {
			if strings.Contains(arg, value) {
				return true
			}
		}
	}
	return false
}
