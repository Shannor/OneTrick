package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	firestoredriven "oneTrick/adapters/driven/firestore"
	"time"

	"cloud.google.com/go/firestore"
)

// fixtureDatabase is both the isolated source database and fixture version.
const fixtureDatabase = "preview-fixtures-v2"

func main() {
	project := flag.String("project", "", "Firestore project ID (required)")
	database := flag.String("database", "", "Versioned fixture source database ID (required)")
	flag.Parse()

	if err := seed(*project, *database); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Seeded %s/%s with Preview Guardian, Preview Regular, and Preview Veteran\n", *project, *database)
}

func seed(project, database string) error {
	if project == "" || database != fixtureDatabase {
		return errors.New("set -project and -database=" + fixtureDatabase)
	}
	fixtures, err := buildFixtures()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db, err := firestore.NewClientWithDatabase(ctx, project, database)
	if err != nil {
		return fmt.Errorf("open preview fixture database: %w", err)
	}
	defer db.Close()
	return firestoredriven.SeedPreviewFixtures(ctx, db, fixtures)
}
