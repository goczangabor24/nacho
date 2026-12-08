package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/gaborgoczan/nacho/internal/auth"
	"github.com/gaborgoczan/nacho/internal/db"
)

// This test needs a migrated database in TEST_DATABASE_URL. It runs inside a
// transaction that is rolled back, so it leaves no rows behind. It skips when
// the variable is unset.
func TestStockCountQueriesIntegration(t *testing.T) {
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

	q := db.New(tx)
	suffix := time.Now().UnixNano()

	userID, err := q.CreateUser(ctx, db.CreateUserParams{
		Username:     fmt.Sprintf("count-test-%d", suffix),
		DisplayName:  "Count Test",
		Role:         auth.RoleWaiter,
		PasswordHash: "not-a-real-hash",
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	beerID, err := q.CreateProduct(ctx, db.CreateProductParams{
		Name:         fmt.Sprintf("Count Beer %d", suffix),
		Unit:         productUnitPiece,
		PricePerUnit: "500",
		InitialStock: "10",
	})
	if err != nil {
		t.Fatalf("create beer: %v", err)
	}

	wineID, err := q.CreateProduct(ctx, db.CreateProductParams{
		Name:         fmt.Sprintf("Count Wine %d", suffix),
		Unit:         productUnitLiter,
		PricePerUnit: "3200",
		InitialStock: "2.5",
	})
	if err != nil {
		t.Fatalf("create wine: %v", err)
	}

	count1, err := q.CreateStockCount(ctx, db.CreateStockCountParams{
		BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
		WaiterNames:  "Anna, Gabor",
		CreatedBy:    userID,
	})
	if err != nil {
		t.Fatalf("create count: %v", err)
	}

	for _, line := range []db.InsertStockCountLineParams{
		{CountID: count1, ProductID: beerID, Inbound: "0", Closing: "8"},
		{CountID: count1, ProductID: wineID, Inbound: "0.5", Closing: "2"},
	} {
		if err := q.InsertStockCountLine(ctx, line); err != nil {
			t.Fatalf("insert line: %v", err)
		}
	}

	// Before submission the draft uses the current price as a preview and the
	// opening comes from the product's initial stock.
	draft, err := q.ListStockCountLines(ctx, count1)
	if err != nil {
		t.Fatalf("draft lines: %v", err)
	}
	beer, ok := lineFor(draft, beerID)
	if !ok {
		t.Fatal("beer line missing from draft")
	}
	if beer.Opening != "10.000" || beer.Sold != "2.000" || beer.PriceFrozen || beer.LineSum != "1000.000" {
		t.Fatalf("unexpected draft beer line: %+v", beer)
	}

	if err := q.SnapshotStockCountPrices(ctx, count1); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	rows, err := q.SubmitStockCount(ctx, db.SubmitStockCountParams{
		SubmittedBy: sql.NullInt64{Int64: userID, Valid: true},
		ID:          count1,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if rows != 1 {
		t.Fatalf("submit rows: want 1, got %d", rows)
	}

	submitted, err := q.ListStockCountLines(ctx, count1)
	if err != nil {
		t.Fatalf("submitted lines: %v", err)
	}
	beer, _ = lineFor(submitted, beerID)
	wine, _ := lineFor(submitted, wineID)
	if !beer.PriceFrozen || beer.PricePerUnit != "500" || beer.LineSum != "1000.000" {
		t.Fatalf("beer price was not snapshotted: %+v", beer)
	}
	if !wine.PriceFrozen || wine.PricePerUnit != "3200" || wine.Opening != "2.500" || wine.Sold != "1.000" || wine.LineSum != "3200.000" {
		t.Fatalf("unexpected submitted wine line: %+v", wine)
	}

	// Changing the master price must not rewrite the submitted count.
	if err := q.UpdateProduct(ctx, db.UpdateProductParams{
		Name:         fmt.Sprintf("Count Beer %d", suffix),
		Unit:         productUnitPiece,
		PricePerUnit: "600",
		InitialStock: "10",
		ID:           beerID,
	}); err != nil {
		t.Fatalf("update beer price: %v", err)
	}
	afterPriceChange, err := q.ListStockCountLines(ctx, count1)
	if err != nil {
		t.Fatalf("lines after price change: %v", err)
	}
	beer, _ = lineFor(afterPriceChange, beerID)
	if beer.PricePerUnit != "500" || beer.LineSum != "1000.000" {
		t.Fatalf("submitted price changed: %+v", beer)
	}

	// The next count opens from the previous closing and skips wine entirely.
	count2, err := q.CreateStockCount(ctx, db.CreateStockCountParams{
		BusinessDate: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
		WaiterNames:  "Anna",
		CreatedBy:    userID,
	})
	if err != nil {
		t.Fatalf("create second count: %v", err)
	}

	entry, err := q.ListStockCountEntryProducts(ctx, count2)
	if err != nil {
		t.Fatalf("entry products: %v", err)
	}
	beerEntry, ok := entryFor(entry, beerID)
	if !ok {
		t.Fatal("beer missing from entry products")
	}
	wineEntry, ok := entryFor(entry, wineID)
	if !ok {
		t.Fatal("wine missing from entry products")
	}
	if beerEntry.Opening != "8.000" {
		t.Fatalf("beer opening: want 8.000, got %s", beerEntry.Opening)
	}
	if wineEntry.Opening != "2.000" {
		t.Fatalf("wine current stock: want 2.000, got %s", wineEntry.Opening)
	}

	if err := q.InsertStockCountLine(ctx, db.InsertStockCountLineParams{
		CountID: count2, ProductID: beerID, Inbound: "0", Closing: "6",
	}); err != nil {
		t.Fatalf("insert second line: %v", err)
	}
	if err := q.SnapshotStockCountPrices(ctx, count2); err != nil {
		t.Fatalf("snapshot second: %v", err)
	}
	if _, err := q.SubmitStockCount(ctx, db.SubmitStockCountParams{
		SubmittedBy: sql.NullInt64{Int64: userID, Valid: true},
		ID:          count2,
	}); err != nil {
		t.Fatalf("submit second: %v", err)
	}

	secondLines, err := q.ListStockCountLines(ctx, count2)
	if err != nil {
		t.Fatalf("second lines: %v", err)
	}
	if len(secondLines) != 1 {
		t.Fatalf("second count lines: want 1, got %d", len(secondLines))
	}
	if secondLines[0].Opening != "8.000" || secondLines[0].Sold != "2.000" || secondLines[0].PricePerUnit != "600" || secondLines[0].LineSum != "1200.000" {
		t.Fatalf("unexpected second line: %+v", secondLines[0])
	}

	// A historical count keeps its own opening when a later count is submitted.
	firstAgain, err := q.ListStockCountLines(ctx, count1)
	if err != nil {
		t.Fatalf("reload first lines: %v", err)
	}
	beer, _ = lineFor(firstAgain, beerID)
	if beer.Opening != "10.000" {
		t.Fatalf("first count opening changed: %s", beer.Opening)
	}

	// Skipping wine keeps its last submitted closing as current stock.
	current, err := q.ListStockCountEntryProducts(ctx, 0)
	if err != nil {
		t.Fatalf("current stock: %v", err)
	}
	wineEntry, ok = entryFor(current, wineID)
	if !ok {
		t.Fatal("wine missing from current stock")
	}
	if wineEntry.Opening != "2.000" {
		t.Fatalf("wine current stock after skip: want 2.000, got %s", wineEntry.Opening)
	}

	hasStock, err := q.ProductHasSubmittedStock(ctx, beerID)
	if err != nil {
		t.Fatalf("has submitted stock: %v", err)
	}
	if !hasStock {
		t.Fatal("beer must report submitted stock")
	}

	// One open draft per waiter. This statement aborts the transaction, so it
	// must come last; the deferred rollback cleans up.
	if _, err := q.CreateStockCount(ctx, db.CreateStockCountParams{
		BusinessDate: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
		WaiterNames:  "Anna",
		CreatedBy:    userID,
	}); err != nil {
		t.Fatalf("create first draft: %v", err)
	}
	if _, err := q.CreateStockCount(ctx, db.CreateStockCountParams{
		BusinessDate: time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC),
		WaiterNames:  "Anna",
		CreatedBy:    userID,
	}); !isUniqueViolation(err) {
		t.Fatalf("want unique violation for a second draft, got %v", err)
	}
}

func TestProductDeleteWithStockCountIsRestricted(t *testing.T) {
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

	q := db.New(tx)
	suffix := time.Now().UnixNano()

	userID, err := q.CreateUser(ctx, db.CreateUserParams{
		Username:     fmt.Sprintf("delete-test-%d", suffix),
		DisplayName:  "Delete Test",
		Role:         auth.RoleWaiter,
		PasswordHash: "not-a-real-hash",
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	productID, err := q.CreateProduct(ctx, db.CreateProductParams{
		Name:         fmt.Sprintf("Delete Beer %d", suffix),
		Unit:         productUnitPiece,
		PricePerUnit: "500",
		InitialStock: "10",
	})
	if err != nil {
		t.Fatalf("create product: %v", err)
	}

	countID, err := q.CreateStockCount(ctx, db.CreateStockCountParams{
		BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
		WaiterNames:  "Anna",
		CreatedBy:    userID,
	})
	if err != nil {
		t.Fatalf("create count: %v", err)
	}

	if err := q.InsertStockCountLine(ctx, db.InsertStockCountLineParams{
		CountID: countID, ProductID: productID, Inbound: "0", Closing: "8",
	}); err != nil {
		t.Fatalf("insert line: %v", err)
	}

	if err := q.DeleteProduct(ctx, productID); !isForeignKeyViolation(err) {
		t.Fatalf("want foreign key violation, got %v", err)
	}
}

func TestSoldOnlyEntryIntegration(t *testing.T) {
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

	q := db.New(tx)
	suffix := time.Now().UnixNano()

	userID, err := q.CreateUser(ctx, db.CreateUserParams{
		Username:     fmt.Sprintf("sold-test-%d", suffix),
		DisplayName:  "Sold Test",
		Role:         auth.RoleWaiter,
		PasswordHash: "not-a-real-hash",
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	productID, err := q.CreateProduct(ctx, db.CreateProductParams{
		Name:         fmt.Sprintf("Sold Wine %d", suffix),
		Unit:         productUnitLiter,
		PricePerUnit: "3200",
		InitialStock: "2.5",
	})
	if err != nil {
		t.Fatalf("create product: %v", err)
	}

	countID, err := q.CreateStockCount(ctx, db.CreateStockCountParams{
		BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
		WaiterNames:  "Anna",
		CreatedBy:    userID,
	})
	if err != nil {
		t.Fatalf("create count: %v", err)
	}

	products, err := q.ListStockCountEntryProducts(ctx, countID)
	if err != nil {
		t.Fatalf("entry products: %v", err)
	}
	entry, ok := entryFor(products, productID)
	if !ok {
		t.Fatal("product missing from entry products")
	}

	// A comma decimal and sold-only input must store the calculated closing.
	lines, problems := parseCountLines(map[string][]string{
		fmt.Sprintf("inbound_%d", productID): {"0,5"},
		fmt.Sprintf("sold_%d", productID):    {"1,25"},
	}, products)
	if len(problems) != 0 {
		t.Fatalf("unexpected problems: %+v", problems)
	}
	if len(lines) != 1 {
		t.Fatalf("want one line, got %d", len(lines))
	}
	if lines[0].Inbound != "0.5" || lines[0].Sold != "1.25" || lines[0].Closing != "1.75" {
		t.Fatalf("unexpected solved line: %+v", lines[0])
	}

	header := countHeader{BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), WaiterNames: "Anna"}
	if err := saveCountDraft(ctx, q, countID, header, lines); err != nil {
		t.Fatalf("save draft: %v", err)
	}

	saved, err := q.ListStockCountLines(ctx, countID)
	if err != nil {
		t.Fatalf("saved lines: %v", err)
	}
	line, ok := lineFor(saved, productID)
	if !ok {
		t.Fatal("saved line missing")
	}
	if line.Opening != entry.Opening || line.Inbound != "0.500" || line.Closing != "1.750" || line.Sold != "1.250" {
		t.Fatalf("unexpected saved line: %+v", line)
	}
}

func lineFor(lines []db.ListStockCountLinesRow, productID int64) (db.ListStockCountLinesRow, bool) {
	for _, line := range lines {
		if line.ProductID == productID {
			return line, true
		}
	}
	return db.ListStockCountLinesRow{}, false
}

func entryFor(products []db.ListStockCountEntryProductsRow, productID int64) (db.ListStockCountEntryProductsRow, bool) {
	for _, product := range products {
		if product.ID == productID {
			return product, true
		}
	}
	return db.ListStockCountEntryProductsRow{}, false
}
