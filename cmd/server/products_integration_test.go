package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/gaborgoczan/nacho/internal/db"
)

// This test needs a migrated database in TEST_DATABASE_URL. It runs inside a
// transaction that is rolled back, and uses unique product names, so it does
// not conflict with other packages' integration tests sharing the database.
// It skips when the variable is unset.
func TestProductQueriesIntegration(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}

	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { sqlDB.Close() })

	ctx := context.Background()
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	t.Cleanup(func() { tx.Rollback() })

	queries := db.New(tx)

	name := fmt.Sprintf("Beer %d", time.Now().UnixNano())
	id, err := queries.CreateProduct(ctx, db.CreateProductParams{
		Name:         name,
		Unit:         "piece",
		PricePerUnit: "3",
		InitialStock: "12",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	product, err := queries.GetProduct(ctx, id)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if product.Name != name || product.Unit != "piece" || product.PricePerUnit != "3" || product.InitialStock != "12.000" {
		t.Fatalf("unexpected product: %+v", product)
	}
	if !product.Active {
		t.Fatal("new product must be active")
	}

	err = queries.UpdateProduct(ctx, db.UpdateProductParams{
		Name:         name,
		Unit:         "liter",
		PricePerUnit: "4",
		InitialStock: "10.5",
		ID:           id,
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}

	err = queries.SetProductActive(ctx, db.SetProductActiveParams{Active: false, ID: id})
	if err != nil {
		t.Fatalf("deactivate: %v", err)
	}

	product, err = queries.GetProduct(ctx, id)
	if err != nil {
		t.Fatalf("get after update: %v", err)
	}
	if product.Unit != "liter" || product.PricePerUnit != "4" || product.InitialStock != "10.500" || product.Active {
		t.Fatalf("update not persisted: %+v", product)
	}

	// A second product proves delete removes only the requested row.
	otherName := fmt.Sprintf("Wine %d", time.Now().UnixNano())
	otherID, err := queries.CreateProduct(ctx, db.CreateProductParams{
		Name:         otherName,
		Unit:         "piece",
		PricePerUnit: "1",
		InitialStock: "0",
	})
	if err != nil {
		t.Fatalf("create other: %v", err)
	}

	if err := queries.DeleteProduct(ctx, id); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := queries.GetProduct(ctx, id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted product must be gone, got %v", err)
	}
	if _, err := queries.GetProduct(ctx, otherID); err != nil {
		t.Fatalf("delete removed the wrong product: %v", err)
	}

	// Names are unique regardless of case. This statement aborts the
	// transaction, so it must come last; the deferred rollback cleans up.
	_, err = queries.CreateProduct(ctx, db.CreateProductParams{
		Name:         strings.ToLower(otherName),
		Unit:         "liter",
		PricePerUnit: "1",
		InitialStock: "0",
	})
	if !isUniqueViolation(err) {
		t.Fatalf("want unique violation, got %v", err)
	}
}
