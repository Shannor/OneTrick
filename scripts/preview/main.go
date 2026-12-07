package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const seedMarkerPath = "previewMetadata/sandboxSeed"

var imageTagPattern = regexp.MustCompile(`^[a-f0-9]{40}$`)
var projectIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
var regionPattern = regexp.MustCompile(`^[a-z]+-[a-z0-9-]+[0-9]+$`)
var artifactRepositoryPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
var serviceAccountPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]@[a-z][a-z0-9-]{4,28}[a-z0-9]\.iam\.gserviceaccount\.com$`)
var databaseIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{2,61}[a-z0-9]$`)

type commandRunner interface {
	Run(context.Context, string, ...string) ([]byte, error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return output, nil
}

type deployConfig struct {
	branch                string
	imageTag              string
	projectID             string
	region                string
	artifactRepository    string
	seedProjectID         string
	seedDatabaseID        string
	seedVersion           string
	runtimeServiceAccount string
	manifestDatabaseID    string
	d2APIKeySecret        string
	d2ClientIDSecret      string
	d2ClientSecretSecret  string
}

type previewNames struct {
	slug        string
	databaseID  string
	serviceName string
}

type firestoreDatabase struct {
	Name string `json:"name"`
}

type firebaseFirestoreDatabaseConfig struct {
	Database string `json:"database"`
	Rules    string `json:"rules"`
	Indexes  string `json:"indexes"`
}

type firebaseConfig struct {
	Firestore []firebaseFirestoreDatabaseConfig `json:"firestore"`
}

func main() {
	if len(os.Args) < 2 {
		fatal("expected a subcommand: name or deploy")
	}

	switch os.Args[1] {
	case "name":
		if err := runName(os.Args[2:]); err != nil {
			fatal(err.Error())
		}
	case "deploy":
		if err := runDeployCommand(os.Args[2:]); err != nil {
			fatal(err.Error())
		}
	default:
		fatal("expected a subcommand: name or deploy")
	}
}

func runName(args []string) error {
	flags := flag.NewFlagSet("name", flag.ContinueOnError)
	branch := flags.String("branch", "", "Git branch name to deploy")
	if err := flags.Parse(args); err != nil {
		return err
	}
	names, err := namesForBranch(*branch)
	if err != nil {
		return err
	}
	fmt.Println(names.slug)
	return nil
}

func runDeployCommand(args []string) error {
	flags := flag.NewFlagSet("deploy", flag.ContinueOnError)
	config := deployConfig{}
	flags.StringVar(&config.branch, "branch", "", "Git branch name to deploy")
	flags.StringVar(&config.imageTag, "image-tag", "", "40-character Git commit SHA used as the image tag")
	flags.StringVar(&config.projectID, "project", "", "GCP project ID for the preview service and database")
	flags.StringVar(&config.region, "region", "", "Cloud Run, Artifact Registry, and Firestore region")
	flags.StringVar(&config.artifactRepository, "artifact-repository", "", "Existing Artifact Registry repository name")
	flags.StringVar(&config.seedProjectID, "seed-project", "", "GCP project ID containing curated preview fixtures")
	flags.StringVar(&config.seedDatabaseID, "seed-database", "", "Named Firestore database containing curated preview fixtures")
	flags.StringVar(&config.seedVersion, "seed-version", "", "Immutable identifier for the curated fixture set")
	flags.StringVar(&config.runtimeServiceAccount, "runtime-service-account", "", "Cloud Run runtime service account email")
	flags.StringVar(&config.manifestDatabaseID, "manifest-database", "", "Named database containing shared Destiny manifest data")
	flags.StringVar(&config.d2APIKeySecret, "d2-api-key-secret", "", "Secret Manager secret ID containing the preview Bungie API key")
	flags.StringVar(&config.d2ClientIDSecret, "d2-client-id-secret", "", "Secret Manager secret ID containing the preview Bungie client ID")
	flags.StringVar(&config.d2ClientSecretSecret, "d2-client-secret-secret", "", "Secret Manager secret ID containing the preview Bungie client secret")
	if err := flags.Parse(args); err != nil {
		return err
	}
	names, err := validateDeployConfig(config)
	if err != nil {
		return err
	}
	url, err := deploy(context.Background(), config, names, execRunner{})
	if err != nil {
		return err
	}
	fmt.Printf("Preview URL: %s\nBranch slug: %s\nFirestore database: %s\n", url, names.slug, names.databaseID)
	if summaryPath := os.Getenv("GITHUB_STEP_SUMMARY"); summaryPath != "" {
		if err := appendDeploySummary(summaryPath, url, names); err != nil {
			return fmt.Errorf("write GitHub step summary: %w", err)
		}
	}
	return nil
}

func appendDeploySummary(path, url string, names previewNames) error {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = fmt.Fprintf(file, "\n### Backend preview deployed\n\n- Service: `%s`\n- URL: %s\n- Firestore database: `%s`\n", names.serviceName, url, names.databaseID)
	return err
}

func fatal(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(1)
}

func namesForBranch(branch string) (previewNames, error) {
	if !validGitBranch(branch) {
		return previewNames{}, fmt.Errorf("invalid Git branch name %q", branch)
	}

	digest := sha256.Sum256([]byte(branch))
	base := strings.ToLower(branch)
	var slugBuilder strings.Builder
	lastWasSeparator := false
	for _, char := range base {
		if char >= 'a' && char <= 'z' || char >= '0' && char <= '9' {
			slugBuilder.WriteRune(char)
			lastWasSeparator = false
		} else if !lastWasSeparator && slugBuilder.Len() > 0 {
			slugBuilder.WriteByte('-')
			lastWasSeparator = true
		}
	}
	base = strings.Trim(slugBuilder.String(), "-")
	if base == "" {
		base = "branch"
	}
	if len(base) > 27 {
		base = strings.TrimRight(base[:27], "-")
	}
	slug := fmt.Sprintf("%s-%s", base, hex.EncodeToString(digest[:6]))
	return previewNames{
		slug:        slug,
		databaseID:  "sbx-" + slug,
		serviceName: "onetrick-" + slug,
	}, nil
}

func validGitBranch(branch string) bool {
	if branch == "" || branch == "@" || strings.HasPrefix(branch, "-") || strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") || strings.HasSuffix(branch, ".") {
		return false
	}
	if strings.ContainsAny(branch, " ~^:?*[\\") || strings.Contains(branch, "..") || strings.Contains(branch, "@{") || strings.Contains(branch, "//") {
		return false
	}
	for _, part := range strings.Split(branch, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
		for _, char := range part {
			if char < 0x20 || char == 0x7f {
				return false
			}
		}
	}
	return true
}

func validateDeployConfig(config deployConfig) (previewNames, error) {
	names, err := namesForBranch(config.branch)
	if err != nil {
		return previewNames{}, err
	}
	if !imageTagPattern.MatchString(config.imageTag) {
		return previewNames{}, fmt.Errorf("image tag must be a lowercase 40-character Git commit SHA")
	}
	if !projectIDPattern.MatchString(config.projectID) || !regionPattern.MatchString(config.region) || !artifactRepositoryPattern.MatchString(config.artifactRepository) || !projectIDPattern.MatchString(config.seedProjectID) || !validDatabaseID(config.seedDatabaseID) || config.seedVersion == "" || !serviceAccountPattern.MatchString(config.runtimeServiceAccount) {
		return previewNames{}, errors.New("project, region, artifact repository, seed project/database/version, and runtime service account are required")
	}
	if !validDatabaseID(config.manifestDatabaseID) || strings.HasPrefix(config.manifestDatabaseID, "sbx-") {
		return previewNames{}, errors.New("manifest database must be a named database outside the preview sandbox namespace")
	}
	for name, secret := range map[string]string{
		"D2 API key":       config.d2APIKeySecret,
		"D2 client ID":     config.d2ClientIDSecret,
		"D2 client secret": config.d2ClientSecretSecret,
	} {
		if !validSecretID(secret) {
			return previewNames{}, fmt.Errorf("%s Secret Manager ID is invalid", name)
		}
	}
	if config.seedProjectID == config.projectID && config.seedDatabaseID == names.databaseID {
		return previewNames{}, errors.New("seed source and branch target must be different Firestore databases")
	}
	if config.seedProjectID == config.projectID && config.seedDatabaseID == config.manifestDatabaseID {
		return previewNames{}, errors.New("manifest database must be different from the curated fixture database")
	}
	return names, nil
}

func validDatabaseID(id string) bool {
	return len(id) >= 4 && len(id) <= 63 && databaseIDPattern.MatchString(id)
}

func validSecretID(id string) bool {
	if id == "" {
		return false
	}
	for _, char := range id {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_') {
			return false
		}
	}
	return true
}

func deploy(ctx context.Context, config deployConfig, names previewNames, runner commandRunner) (string, error) {
	databasesJSON, err := runner.Run(ctx, "gcloud", "firestore", "databases", "list", "--project="+config.projectID, "--format=json")
	if err != nil {
		return "", err
	}
	manifestExists, err := databaseExists(databasesJSON, config.manifestDatabaseID)
	if err != nil {
		return "", err
	}
	if !manifestExists {
		return "", fmt.Errorf("shared manifest database %q does not exist in project %q", config.manifestDatabaseID, config.projectID)
	}
	branchDatabaseExists, err := databaseExists(databasesJSON, names.databaseID)
	if err != nil {
		return "", err
	}

	image := fmt.Sprintf("%s-docker.pkg.dev/%s/%s/onetrick:%s", config.region, config.projectID, config.artifactRepository, config.imageTag)
	sourceImage := "onetrick-preview:" + config.imageTag
	if err := run(ctx, runner, "docker", "tag", sourceImage, image); err != nil {
		return "", err
	}
	if err := run(ctx, runner, "gcloud", "auth", "configure-docker", config.region+"-docker.pkg.dev", "--quiet"); err != nil {
		return "", err
	}
	if err := run(ctx, runner, "docker", "push", image); err != nil {
		return "", err
	}

	if !branchDatabaseExists {
		if err := run(ctx, runner, "gcloud", "firestore", "databases", "create", "--database="+names.databaseID, "--location="+config.region, "--type=firestore-native", "--delete-protection", "--project="+config.projectID, "--quiet"); err != nil {
			return "", err
		}
	}
	if err := deployFirestoreConfig(ctx, runner, config.projectID, names.databaseID); err != nil {
		return "", err
	}
	if err := run(ctx, runner, "go", "run", "./scripts/sync_db/main.go",
		"-project="+config.seedProjectID,
		"-source-db="+config.seedDatabaseID,
		"-target-project="+config.projectID,
		"-target-db="+names.databaseID,
		"-emulator=",
		"-skip-manifest",
		"-seed-marker="+seedMarkerPath,
		"-seed-version="+config.seedVersion,
	); err != nil {
		return "", err
	}

	if err := run(ctx, runner, "gcloud", "run", "deploy", names.serviceName,
		"--image="+image,
		"--project="+config.projectID,
		"--region="+config.region,
		"--service-account="+config.runtimeServiceAccount,
		"--port=8080",
		"--cpu=1",
		"--memory=1Gi",
		"--cpu-throttling",
		"--min=0",
		"--max=2",
		"--no-allow-unauthenticated",
		"--ingress=all",
		"--set-env-vars=ENVIRONMENT=dev,GCP_PROJECT_ID="+config.projectID+",FIRESTORE_DATABASE_ID="+names.databaseID+",MANIFEST_DATABASE_ID="+config.manifestDatabaseID,
		"--set-secrets=D2_API_KEY="+config.d2APIKeySecret+":latest,D2_CLIENT_ID="+config.d2ClientIDSecret+":latest,D2_CLIENT_SECRET="+config.d2ClientSecretSecret+":latest",
		"--quiet",
	); err != nil {
		return "", err
	}
	output, err := runner.Run(ctx, "gcloud", "run", "services", "describe", names.serviceName, "--project="+config.projectID, "--region="+config.region, "--format=value(status.url)")
	if err != nil {
		return "", err
	}
	url := strings.TrimSpace(string(output))
	if url == "" {
		return "", errors.New("Cloud Run did not return a service URL")
	}
	return url, nil
}

func deployFirestoreConfig(ctx context.Context, runner commandRunner, projectID, databaseID string) error {
	config := firebaseConfig{
		Firestore: []firebaseFirestoreDatabaseConfig{{
			Database: databaseID,
			Rules:    "firestore.rules",
			Indexes:  "firestore.indexes.json",
		}},
	}
	data, err := json.Marshal(config)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(".", ".firebase-preview-*.json")
	if err != nil {
		return fmt.Errorf("create temporary Firebase config: %w", err)
	}
	configPath := file.Name()
	defer os.Remove(configPath)
	if _, err := file.Write(data); err != nil {
		file.Close()
		return fmt.Errorf("write temporary Firebase config: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close temporary Firebase config: %w", err)
	}
	if err := run(ctx, runner, "npx", "--yes", "firebase-tools", "deploy", "--only=firestore", "--project="+projectID, "--non-interactive", "--config="+filepath.Base(configPath)); err != nil {
		return err
	}
	return nil
}

func databaseExists(data []byte, databaseID string) (bool, error) {
	var databases []firestoreDatabase
	if err := json.Unmarshal(data, &databases); err != nil {
		return false, fmt.Errorf("parse Firestore database list: %w", err)
	}
	for _, database := range databases {
		parts := strings.Split(database.Name, "/")
		if len(parts) != 4 || parts[0] != "projects" || parts[2] != "databases" || parts[3] == "" {
			return false, fmt.Errorf("unexpected Firestore database resource name %q", database.Name)
		}
		if parts[3] == databaseID {
			return true, nil
		}
	}
	return false, nil
}

func run(ctx context.Context, runner commandRunner, name string, args ...string) error {
	output, err := runner.Run(ctx, name, args...)
	if err != nil {
		return fmt.Errorf("%s %s failed: %w", name, strings.Join(args, " "), err)
	}
	if len(output) > 0 {
		fmt.Print(string(output))
	}
	return nil
}
