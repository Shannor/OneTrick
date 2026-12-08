package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
)

const (
	deleteProtectionEnabled  = "DELETE_PROTECTION_ENABLED"
	deleteProtectionDisabled = "DELETE_PROTECTION_DISABLED"
)

type cleanupConfig struct {
	projectID          string
	region             string
	seedProjectID      string
	seedDatabaseID     string
	manifestDatabaseID string
	apply              bool
}

type previewService struct {
	Metadata struct {
		Name string
	}
	Spec struct {
		Template struct {
			Spec struct {
				ServiceAccountName string
			}
		}
	}
}

type sandboxDatabase struct {
	Name                  string
	UID                   string
	Etag                  string
	Type                  string
	DeleteProtectionState string
}

func runCleanupCommand(args []string) error {
	flags := flag.NewFlagSet("cleanup", flag.ContinueOnError)
	branch := flags.String("branch", "", "Full branch name of the preview to remove")
	config := cleanupConfig{}
	flags.StringVar(&config.projectID, "project", "", "Project containing the preview services and database")
	flags.StringVar(&config.region, "region", "", "Cloud Run preview region")
	flags.StringVar(&config.seedProjectID, "seed-project", "", "Project containing the curated fixture database")
	flags.StringVar(&config.seedDatabaseID, "seed-database", "", "Name of the curated fixture database")
	flags.StringVar(&config.manifestDatabaseID, "manifest-database", "", "Name of the shared manifest database")
	flags.BoolVar(&config.apply, "apply", false, "Remove the preview resources instead of printing the plan")
	if err := flags.Parse(args); err != nil {
		return err
	}
	names, err := namesForBranch(*branch)
	if err != nil {
		return err
	}
	if !projectIDPattern.MatchString(config.projectID) || !regionPattern.MatchString(config.region) ||
		!projectIDPattern.MatchString(config.seedProjectID) || !validDatabaseID(config.seedDatabaseID) ||
		!validDatabaseID(config.manifestDatabaseID) {
		return errors.New("project, region, seed project/database, and manifest database are required")
	}
	if names.databaseID == config.manifestDatabaseID ||
		(config.seedProjectID == config.projectID && names.databaseID == config.seedDatabaseID) {
		return fmt.Errorf("cleanup would target a shared database: %s", names.databaseID)
	}
	return cleanupPreview(context.Background(), execRunner{}, config, names)
}

func cleanupPreview(ctx context.Context, runner commandRunner, config cleanupConfig, names previewNames) error {
	project := "--project=" + config.projectID
	region := "--region=" + config.region
	accountDomain := "@" + config.projectID + ".iam.gserviceaccount.com"
	uiName := "onetrickui-" + names.slug
	uiAccount := "otpui-" + strings.TrimPrefix(names.runtimeAccountID, "otp-") + accountDomain
	targets := []struct {
		name    string
		account string
	}{
		{uiName, uiAccount},
		{names.serviceName, names.runtimeAccountID + accountDomain},
	}

	services, err := listCleanupServices(ctx, runner, project, region)
	if err != nil {
		return err
	}
	var serviceNames []string
	for _, target := range targets {
		index := slices.IndexFunc(services, func(service previewService) bool {
			return service.Metadata.Name == target.name
		})
		if index < 0 {
			continue
		}
		if services[index].Spec.Template.Spec.ServiceAccountName != target.account {
			return fmt.Errorf("Cloud Run service %s does not use its branch runtime account", target.name)
		}
		serviceNames = append(serviceNames, target.name)
	}

	database, err := findSandboxDatabase(ctx, runner, config.projectID, names.databaseID)
	if err != nil {
		return err
	}
	fmt.Println("### Preview teardown plan")
	fmt.Printf("\nProject `%s` · Region `%s`\n\n", config.projectID, config.region)
	for _, service := range serviceNames {
		fmt.Printf("- Cloud Run service `%s`\n", service)
	}
	if database.Name != "" {
		fmt.Printf("- Firestore database `%s`\n", names.databaseID)
	}
	if len(serviceNames) == 0 && database.Name == "" {
		fmt.Println("The branch resources are already absent.")
		return nil
	}
	if !config.apply {
		return nil
	}

	// Delete UI before the backend it calls. Leave the database intact if either deletion fails.
	for _, service := range serviceNames {
		if err := run(ctx, runner, "gcloud", "run", "services", "delete", service, project, region, "--quiet"); err != nil {
			return fmt.Errorf("remove preview service %s: %w", service, err)
		}
		fmt.Printf("- Removed service `%s`\n", service)
	}
	if database.Name == "" {
		return nil
	}
	services, err = listCleanupServices(ctx, runner, project, region)
	if err != nil {
		return err
	}
	for _, service := range services {
		if service.Metadata.Name == uiName || service.Metadata.Name == names.serviceName {
			return fmt.Errorf("preview service %s still exists; keeping Firestore database %s", service.Metadata.Name, names.databaseID)
		}
	}
	if err := deleteSandboxDatabase(ctx, runner, project, "--database="+names.databaseID, database); err != nil {
		return err
	}
	fmt.Printf("- Removed Firestore database `%s`\n", names.databaseID)
	return nil
}

func listCleanupServices(ctx context.Context, runner commandRunner, project, region string) ([]previewService, error) {
	output, err := runner.Run(ctx, "gcloud", "run", "services", "list", project, region, "--format=json")
	if err != nil {
		return nil, err
	}
	var services []previewService
	if err := json.Unmarshal(output, &services); err != nil {
		return nil, fmt.Errorf("parse Cloud Run services: %w", err)
	}
	if services == nil {
		return nil, errors.New("Cloud Run inventory was not returned")
	}
	return services, nil
}

func findSandboxDatabase(ctx context.Context, runner commandRunner, projectID, databaseID string) (sandboxDatabase, error) {
	output, err := runner.Run(ctx, "gcloud", "firestore", "databases", "list", "--project="+projectID, "--format=json")
	if err != nil {
		return sandboxDatabase{}, err
	}
	var databases []sandboxDatabase
	if err := json.Unmarshal(output, &databases); err != nil {
		return sandboxDatabase{}, fmt.Errorf("parse Firestore database list: %w", err)
	}
	if databases == nil {
		return sandboxDatabase{}, errors.New("Firestore database inventory was not returned")
	}
	name := "projects/" + projectID + "/databases/" + databaseID
	for _, database := range databases {
		if database.Name == name {
			if database.Type != "FIRESTORE_NATIVE" || database.UID == "" || database.Etag == "" ||
				(database.DeleteProtectionState != deleteProtectionEnabled && database.DeleteProtectionState != deleteProtectionDisabled) {
				return sandboxDatabase{}, fmt.Errorf("database %s lacks validated Firestore Native metadata", name)
			}
			return database, nil
		}
	}
	return sandboxDatabase{}, nil
}

func deleteSandboxDatabase(ctx context.Context, runner commandRunner, project, target string, database sandboxDatabase) error {
	etag := database.Etag
	if database.DeleteProtectionState == deleteProtectionEnabled {
		if err := run(ctx, runner, "gcloud", "firestore", "databases", "update", target, project, "--no-delete-protection", "--quiet"); err != nil {
			return fmt.Errorf("disable sandbox delete protection: %w", err)
		}
		current, err := describeSandboxDatabase(ctx, runner, project, target)
		if err != nil {
			return fmt.Errorf("confirm sandbox identity after disabling delete protection: %w", err)
		}
		if current.Name != database.Name || current.UID != database.UID || current.Etag == "" ||
			current.DeleteProtectionState != deleteProtectionDisabled {
			return fmt.Errorf("expected the same unprotected Firestore database %s after updating it", database.Name)
		}
		etag = current.Etag
	}
	if err := run(ctx, runner, "gcloud", "firestore", "databases", "delete", target, project, "--etag="+etag, "--quiet"); err != nil {
		if database.DeleteProtectionState == deleteProtectionEnabled {
			current, checkErr := describeSandboxDatabase(ctx, runner, project, target)
			if checkErr == nil && current.Name == database.Name && current.UID == database.UID &&
				current.DeleteProtectionState == deleteProtectionDisabled {
				checkErr = run(ctx, runner, "gcloud", "firestore", "databases", "update", target, project, "--delete-protection", "--quiet")
			}
			err = errors.Join(err, checkErr)
		}
		return fmt.Errorf("remove sandbox database %s: %w", database.Name, err)
	}
	return nil
}

func describeSandboxDatabase(ctx context.Context, runner commandRunner, project, databaseArg string) (sandboxDatabase, error) {
	output, err := runner.Run(ctx, "gcloud", "firestore", "databases", "describe", databaseArg, project, "--format=json")
	if err != nil {
		return sandboxDatabase{}, err
	}
	var database sandboxDatabase
	if err := json.Unmarshal(output, &database); err != nil {
		return sandboxDatabase{}, fmt.Errorf("parse Firestore database: %w", err)
	}
	return database, nil
}
