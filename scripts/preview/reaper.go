package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"oneTrick/set"
)

const orphanAge = 7 * 24 * time.Hour

var reaperSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,26}-[a-f0-9]{12}$`)
var branchAccountHashPattern = regexp.MustCompile(`^[a-f0-9]{24}$`)

type inventoryService struct {
	previewService
	Status struct {
		LatestCreatedRevisionName string
	}
}

type inventoryRevision struct {
	Metadata struct {
		Name              string
		CreationTimestamp time.Time
	}
}

type inventoryDatabase struct {
	sandboxDatabase
	LocationID string
	CreateTime time.Time
	UpdateTime time.Time
}

type previewInventoryGroup struct {
	resources []string
	latest    time.Time
	unknown   bool
}

func (group previewInventoryGroup) withResource(name string, timestamp time.Time) previewInventoryGroup {
	group.resources = append(group.resources, name)
	group.unknown = group.unknown || timestamp.IsZero()
	if timestamp.After(group.latest) {
		group.latest = timestamp
	}
	return group
}

func runReaperCommand(args []string) error {
	flags := flag.NewFlagSet("reaper", flag.ContinueOnError)
	project := flags.String("project", "", "Project containing the previews")
	region := flags.String("region", "", "Cloud Run preview region")
	seedProject := flags.String("seed-project", "", "Project containing the curated fixture database")
	seedDatabase := flags.String("seed-database", "", "Name of the curated fixture database")
	manifestDatabase := flags.String("manifest-database", "", "Name of the shared manifest database")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("reaper does not accept positional arguments")
	}
	if !projectIDPattern.MatchString(*project) || !regionPattern.MatchString(*region) ||
		!projectIDPattern.MatchString(*seedProject) || !validDatabaseID(*seedDatabase) || !validDatabaseID(*manifestDatabase) {
		return errors.New("project, region, seed project/database, and manifest database are required")
	}
	var branches []string
	if err := json.Unmarshal([]byte(os.Getenv("PREVIEW_ACTIVE_BRANCHES")), &branches); err != nil || branches == nil {
		return errors.New("PREVIEW_ACTIVE_BRANCHES must contain the active branches from both repositories as a JSON array")
	}
	active := set.New[string]()
	for _, branch := range branches {
		names, err := namesForBranch(branch)
		if err != nil {
			return err
		}
		active.Add(names.slug)
	}
	protectedDatabases := set.FromSlice([]string{*manifestDatabase})
	if *seedProject == *project {
		protectedDatabases.Add(*seedDatabase)
	}
	now := time.Now().UTC()
	groups, err := inventoryPreviews(context.Background(), execRunner{}, *project, *region, active, protectedDatabases)
	if err != nil {
		return err
	}
	candidates := stalePreviewSlugs(groups, now)
	fmt.Println("### Orphan preview candidates (report only)")
	fmt.Printf("\nProject `%s` · Region `%s`\n\n", *project, *region)
	if len(candidates) == 0 {
		fmt.Println("No eligible groups older than seven days.")
	}
	for _, slug := range candidates {
		group := groups[slug]
		fmt.Printf("- `%s` · most recent resource change %s · %s\n",
			slug, group.latest.UTC().Format(time.RFC3339), strings.Join(slices.Sorted(slices.Values(group.resources)), ", "))
	}
	for _, slug := range slices.Sorted(maps.Keys(groups)) {
		if groups[slug].unknown {
			fmt.Printf("- Kept `%s` because its ownership or age could not be verified.\n", slug)
		}
	}
	return nil
}

func stalePreviewSlugs(groups map[string]previewInventoryGroup, now time.Time) []string {
	cutoff := now.Add(-orphanAge)
	var stale []string
	for slug, group := range groups {
		if !group.unknown && !group.latest.IsZero() && group.latest.Before(cutoff) {
			stale = append(stale, slug)
		}
	}
	slices.Sort(stale)
	return stale
}

func inventoryPreviews(ctx context.Context, runner commandRunner, projectID, region string, active, protectedDatabases *set.Set[string]) (map[string]previewInventoryGroup, error) {
	projectArg, regionArg := "--project="+projectID, "--region="+region
	services, err := listPreviewInventory[inventoryService](ctx, runner, "Cloud Run services", "run", "services", "list", projectArg, regionArg,
		"--format=json(metadata.name,spec.template.spec.serviceAccountName,status.latestCreatedRevisionName)")
	if err != nil {
		return nil, err
	}
	revisions, err := listPreviewInventory[inventoryRevision](ctx, runner, "Cloud Run revisions", "run", "revisions", "list", projectArg, regionArg,
		"--format=json(metadata.name,metadata.creationTimestamp)")
	if err != nil {
		return nil, err
	}
	databases, err := listPreviewInventory[inventoryDatabase](ctx, runner, "Firestore databases", "firestore", "databases", "list", projectArg,
		"--format=json(name,uid,type,locationId,createTime,updateTime)")
	if err != nil {
		return nil, err
	}
	revisionTimes := make(map[string]time.Time, len(revisions))
	for _, revision := range revisions {
		revisionTimes[revision.Metadata.Name] = revision.Metadata.CreationTimestamp
	}
	groups := make(map[string]previewInventoryGroup)
	accountDomain := "@" + projectID + ".iam.gserviceaccount.com"
	for _, service := range services {
		name := service.Metadata.Name
		slug, accountPrefix, recognized := previewServiceIdentity(name)
		if !recognized || active.Contains(slug) {
			continue
		}
		var updated time.Time
		suffix := slug[strings.LastIndexByte(slug, '-')+1:]
		account, matched := strings.CutPrefix(service.Spec.Template.Spec.ServiceAccountName, accountPrefix)
		hash, matchedDomain := strings.CutSuffix(account, accountDomain)
		revision := service.Status.LatestCreatedRevisionName
		if matched && matchedDomain && branchAccountHashPattern.MatchString(hash) && strings.HasPrefix(hash, suffix) &&
			strings.HasPrefix(revision, name+"-") {
			updated = revisionTimes[revision]
		}
		groups[slug] = groups[slug].withResource(name, updated)
	}
	prefix := "projects/" + projectID + "/databases/sbx-"
	for _, database := range databases {
		slug, recognized := strings.CutPrefix(database.Name, prefix)
		if !recognized || !isPreviewSlug(slug) || active.Contains(slug) {
			continue
		}
		timestamp := database.CreateTime
		if database.UpdateTime.After(timestamp) {
			timestamp = database.UpdateTime
		}
		id := "sbx-" + slug
		if database.Type != "FIRESTORE_NATIVE" || database.UID == "" || database.LocationID != region ||
			database.CreateTime.IsZero() || protectedDatabases.Contains(id) {
			timestamp = time.Time{}
		}
		groups[slug] = groups[slug].withResource(id, timestamp)
	}
	return groups, nil
}

func previewServiceIdentity(name string) (slug, accountPrefix string, recognized bool) {
	if slug, ok := strings.CutPrefix(name, "onetrickui-"); ok {
		return slug, "otpui-", isPreviewSlug(slug)
	}
	slug, ok := strings.CutPrefix(name, "onetrick-")
	return slug, "otp-", ok && isPreviewSlug(slug)
}

func isPreviewSlug(slug string) bool {
	return reaperSlugPattern.MatchString(slug) && !strings.Contains(slug, "--")
}

func listPreviewInventory[T any](ctx context.Context, runner commandRunner, resource string, args ...string) ([]T, error) {
	output, err := runner.Run(ctx, "gcloud", args...)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", resource, err)
	}
	var result []T
	if err := json.Unmarshal(output, &result); err != nil {
		return nil, fmt.Errorf("parse %s inventory: %w", resource, err)
	}
	if result == nil {
		return nil, fmt.Errorf("%s inventory was not returned", resource)
	}
	return result, nil
}
