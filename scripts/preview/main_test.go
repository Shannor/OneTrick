package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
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
	if first.slug == second.slug || first.runtimeAccountID == second.runtimeAccountID {
		t.Fatal("case-distinct branch names must not collide")
	}
	if len(first.databaseID) > 63 || len(first.serviceName) > 49 {
		t.Fatalf("generated names exceed resource limits: %#v", first)
	}
	longNames, err := namesForBranch("feature/" + strings.Repeat("long-branch-name-", 20))
	if err != nil {
		t.Fatal(err)
	}
	if len(longNames.databaseID) > 63 || len(longNames.serviceName) > 49 || len(longNames.runtimeAccountID) > 30 {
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
	t.Chdir("../..")
	config := validTestDeployConfig()
	names, err := validateDeployConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{databaseList: `[{"name":"projects/preview/databases/(default)"},{"name":"projects/preview/databases/shared-manifest"}]`}
	url, err := deploy(t.Context(), config, names, runner)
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
	if !runner.hasCallWith("--invoker-iam-check") || !runner.hasCallWith("--no-allow-unauthenticated") || !runner.hasCallWith("--min=0") || !runner.hasCallWith("--max=2") {
		t.Fatal("expected a private, scale-to-zero Cloud Run service with a bounded maximum")
	}
	deployArgs := runner.findCall("gcloud", "run", "deploy")
	if !slices.Contains(deployArgs, "--image=us-central1-docker.pkg.dev/preview-project/previews/onetrick@"+testImageDigest) {
		t.Fatalf("Cloud Run did not deploy the digest reported by docker push: %v", deployArgs)
	}
	if !slices.Contains(deployArgs, "--service-account="+names.runtimeAccountID+"@preview-project.iam.gserviceaccount.com") {
		t.Fatalf("Cloud Run did not use the branch-specific runtime account: %v", deployArgs)
	}
	if !runner.hasCall("gcloud", "run", "services", "get-iam-policy") {
		t.Fatal("expected verification of the deployed service IAM policy")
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
	t.Chdir("../..")
	config := validTestDeployConfig()
	names, err := validateDeployConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{databaseList: `[{"name":"projects/preview/databases/shared-manifest"},{"name":"projects/preview/databases/` + names.databaseID + `"}]`}
	if _, err := deploy(t.Context(), config, names, runner); err != nil {
		t.Fatal(err)
	}
	if runner.hasCall("gcloud", "firestore", "databases", "create") {
		t.Fatal("existing named database must not be recreated")
	}
	if !runner.hasCall("go", "run", "./scripts/sync_db/main.go") {
		t.Fatal("existing database must still run the marker-aware seeder for partial-seed retry")
	}

	failingRunner := &fakeRunner{
		databaseList: `[{"name":"projects/preview/databases/shared-manifest"}]`,
		failCommand:  "gcloud firestore databases create",
	}
	if _, err := deploy(t.Context(), config, names, failingRunner); err == nil {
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
	if _, err := deploy(t.Context(), config, names, runner); err == nil {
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
		branch:               "feature/preview-test",
		imageTag:             strings.Repeat("a", 40),
		projectID:            "preview-project",
		region:               "us-central1",
		artifactRepository:   "previews",
		seedProjectID:        "preview-fixtures",
		seedDatabaseID:       "curated-fixtures",
		seedVersion:          "fixture-set-1",
		manifestDatabaseID:   "shared-manifest",
		d2APIKeySecret:       "preview-d2-api-key",
		d2ClientIDSecret:     "preview-d2-client-id",
		d2ClientSecretSecret: "preview-d2-client-secret",
	}
}

type fakeRunner struct {
	calls            []fakeCall
	databaseList     string
	failCommand      string
	firebaseConfig   []byte
	dockerPushOutput string
	cloudRunService  string
	cloudRunPolicy   string
	indexLists       []string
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
	switch {
	case strings.HasPrefix(command, "gcloud firestore databases list"):
		return []byte(r.databaseList), nil
	case strings.HasPrefix(command, "gcloud firestore indexes composite list"):
		if len(r.indexLists) > 0 {
			output := r.indexLists[0]
			if len(r.indexLists) > 1 {
				r.indexLists = r.indexLists[1:]
			}
			return []byte(output), nil
		}
		return readyTestIndexes(args)
	case strings.HasPrefix(command, "gcloud run services describe"):
		if r.cloudRunService != "" {
			return []byte(r.cloudRunService), nil
		}
		return []byte(`{"status":{"url":"https://onetrick-preview.run.app"}}`), nil
	case strings.HasPrefix(command, "gcloud run services get-iam-policy"):
		if r.cloudRunPolicy != "" {
			return []byte(r.cloudRunPolicy), nil
		}
		return []byte(`{"bindings":[]}`), nil
	case strings.HasPrefix(command, "docker push"):
		if r.dockerPushOutput != "" {
			return []byte(r.dockerPushOutput), nil
		}
		_, tag, _ := strings.Cut(args[1], ":")
		return fmt.Appendf(nil, "%s: digest: %s size: 123\n", tag, testImageDigest), nil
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

const testImageDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func readyTestIndexes(args []string) ([]byte, error) {
	var project, database string
	for _, arg := range args {
		if value, ok := strings.CutPrefix(arg, "--project="); ok {
			project = value
		}
		if value, ok := strings.CutPrefix(arg, "--database="); ok {
			database = value
		}
	}
	data, err := os.ReadFile(firestoreIndexConfigPath)
	if err != nil {
		return nil, err
	}
	var config struct {
		Indexes []firestoreIndex `json:"indexes"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, err
	}
	for i, index := range config.Indexes {
		config.Indexes[i].Name = fmt.Sprintf("projects/%s/databases/%s/collectionGroups/%s/indexes/%d", project, database, index.CollectionGroup, i)
		config.Indexes[i].State = "READY"
	}
	return json.Marshal(config.Indexes)
}

func TestDeployDoesNotPublishURLWhenAccessChecksFail(t *testing.T) {
	t.Chdir("../..")
	for _, test := range []struct {
		name    string
		service string
		policy  string
		want    string
	}{
		{
			name:    "invoker check disabled",
			service: `{"metadata":{"annotations":{"run.googleapis.com/invoker-iam-disabled":"true"}},"status":{"url":"https://onetrick-preview.run.app"}}`,
			want:    "Invoker IAM check",
		},
		{
			name:   "public invoker",
			policy: `{"bindings":[{"role":"roles/run.invoker","members":["allUsers"]}]}`,
			want:   "public IAM binding",
		},
		{
			name:   "any authenticated user",
			policy: `{"bindings":[{"role":"roles/run.invoker","members":["allAuthenticatedUsers"]}]}`,
			want:   "public IAM binding",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := validTestDeployConfig()
			names, err := validateDeployConfig(config)
			if err != nil {
				t.Fatal(err)
			}
			runner := &fakeRunner{
				databaseList:    `[{"name":"projects/preview/databases/shared-manifest"}]`,
				cloudRunService: test.service,
				cloudRunPolicy:  test.policy,
			}
			if url, err := deploy(t.Context(), config, names, runner); url != "" || err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("deploy() = (%q, %v), want no URL and an error containing %q", url, err, test.want)
			}
		})
	}
}

func TestDeployStopsBeforePublishingIfRuntimeAccountIsMissing(t *testing.T) {
	config := validTestDeployConfig()
	names, err := validateDeployConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{
		databaseList: `[{"name":"projects/preview/databases/shared-manifest"}]`,
		failCommand:  "gcloud iam service-accounts describe",
	}
	if url, err := deploy(t.Context(), config, names, runner); url != "" || err == nil || !strings.Contains(err.Error(), names.runtimeAccountID) {
		t.Fatalf("deploy() = (%q, %v), want a branch account error", url, err)
	}
	if runner.hasCall("docker", "push") {
		t.Fatal("image was pushed without its branch runtime account")
	}
}

func TestPushPreviewImageRejectsMissingOrUnrelatedDigest(t *testing.T) {
	for _, output := range []string{
		"pushed layers only",
		strings.Repeat("b", 40) + ": digest: " + testImageDigest + " size: 123",
		strings.Repeat("a", 40) + ": digest: sha256:0123 size: 456",
	} {
		runner := &fakeRunner{dockerPushOutput: output}
		if image, err := pushPreviewImage(t.Context(), runner, validTestDeployConfig()); image != "" || err == nil {
			t.Errorf("pushPreviewImage() = (%q, %v) with output %q", image, err, output)
		}
	}
}

func TestPollFirestoreIndexes(t *testing.T) {
	required := []firestoreIndex{{
		CollectionGroup: "sessions",
		QueryScope:      "COLLECTION",
		Fields: []firestoreIndexField{
			{FieldPath: "userId", Order: "ASCENDING"},
			{FieldPath: "startedAt", Order: "DESCENDING"},
		},
	}}
	const remoteIndex = `[{"name":"projects/preview-project/databases/sbx-example/collectionGroups/sessions/indexes/one","queryScope":"COLLECTION","state":"STATE","fields":[{"fieldPath":"userId","order":"ASCENDING"},{"fieldPath":"startedAt","order":"DESCENDING"},{"fieldPath":"__name__","order":"DESCENDING"}]}]`
	ready := strings.ReplaceAll(remoteIndex, "STATE", "READY")
	building := strings.ReplaceAll(remoteIndex, "STATE", "CREATING")
	for _, test := range []struct {
		name  string
		lists []string
		want  string
	}{
		{name: "wait for all required indexes", lists: []string{`[]`, building, ready}},
		{name: "failed build", lists: []string{strings.ReplaceAll(remoteIndex, "STATE", "NEEDS_REPAIR")}, want: "needs repair"},
		{name: "build timeout", lists: []string{building}, want: "CREATING"},
		{name: "wrong sandbox", lists: []string{strings.ReplaceAll(ready, "sbx-example", "sbx-other")}, want: "missing"},
		{name: "wrong index", lists: []string{strings.ReplaceAll(ready, "startedAt", "endedAt")}, want: "missing"},
		{name: "wrong query scope", lists: []string{strings.ReplaceAll(ready, "COLLECTION", "COLLECTION_GROUP")}, want: "missing"},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				runner := &fakeRunner{indexLists: test.lists}
				err := pollFirestoreIndexes(ctx, runner, "preview-project", "sbx-example", required, time.Second)
				if test.want == "" {
					if err != nil || len(runner.calls) != len(test.lists) {
						t.Fatalf("pollFirestoreIndexes() = %v after %d lists, want success after %d", err, len(runner.calls), len(test.lists))
					}
				} else if err == nil || !strings.Contains(err.Error(), test.want) {
					t.Fatalf("pollFirestoreIndexes() = %v, want %q", err, test.want)
				}
			})
		})
	}
}

func TestDeployStopsBeforeCloudRunWhenIndexBuildFails(t *testing.T) {
	t.Chdir("../..")
	config := validTestDeployConfig()
	names, err := validateDeployConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	indexes, err := readyTestIndexes([]string{"--project=" + config.projectID, "--database=" + names.databaseID})
	if err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{
		databaseList: `[{"name":"projects/preview/databases/shared-manifest"}]`,
		indexLists:   []string{strings.Replace(string(indexes), "READY", "NEEDS_REPAIR", 1)},
	}
	if url, err := deploy(t.Context(), config, names, runner); url != "" || err == nil || !strings.Contains(err.Error(), "needs repair") {
		t.Fatalf("deploy() = (%q, %v), want no URL and an index build error", url, err)
	}
	if runner.hasCall("gcloud", "run", "deploy") {
		t.Fatal("Cloud Run deployment continued after an index build failed")
	}
}
