package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/gaborgoczan/nacho/internal/auth"
	"github.com/gaborgoczan/nacho/internal/db"
)

func TestValidateCorrectionDate(t *testing.T) {
	now := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	date := func(day int) time.Time { return time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC) }

	window := func(previous, next int) db.GetCorrectionNeighbourDatesRow {
		row := db.GetCorrectionNeighbourDatesRow{}
		if previous > 0 {
			row.HasPrevious = true
			row.PreviousDate = date(previous)
		}
		if next > 0 {
			row.HasNext = true
			row.NextDate = date(next)
		}
		return row
	}

	tests := []struct {
		name    string
		date    time.Time
		window  db.GetCorrectionNeighbourDatesRow
		wantErr bool
	}{
		{name: "no neighbours today", date: date(10), window: window(0, 0)},
		{name: "no neighbours tomorrow", date: date(11), window: window(0, 0)},
		{name: "no neighbours day after tomorrow", date: date(12), window: window(0, 0), wantErr: true},
		{name: "between neighbours", date: date(8), window: window(7, 9)},
		{name: "equal to previous", date: date(7), window: window(7, 9), wantErr: true},
		{name: "before previous", date: date(6), window: window(7, 9), wantErr: true},
		{name: "equal to next", date: date(9), window: window(7, 9), wantErr: true},
		{name: "after next", date: date(10), window: window(7, 9), wantErr: true},
		{name: "future wins over neighbours", date: date(20), window: window(1, 25), wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCorrectionDate(tc.date, tc.window, now)
			if tc.wantErr {
				var problem correctionDateError
				if !errors.As(err, &problem) {
					t.Fatalf("want correctionDateError, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestCorrectionLineChanges(t *testing.T) {
	current := []db.ListStockCountLinesRow{
		{ProductID: 1, Name: "Beer", Inbound: "0.000", Closing: "10.000"},
		{ProductID: 2, Name: "Wine", Inbound: "0.000", Closing: "3.000"},
		{ProductID: 3, Name: "Water", Inbound: "0.000", Closing: "2.000"},
	}

	inputs := map[int64]countLineInput{
		// Formatting-only difference: no change.
		1: {ProductID: 1, Inbound: "0", Closing: "10"},
		// A real change.
		2: {ProductID: 2, Inbound: "2", Closing: "4"},
		// Missing product means it was cleared back to untouched.
		// 3 is absent on purpose.
	}

	changes, changed := correctionLineChanges(current, inputs)
	if !changed {
		t.Fatal("expected changes")
	}
	if len(changes) != 2 {
		t.Fatalf("want 2 changed lines, got %d: %+v", len(changes), changes)
	}

	wine := changes[0]
	if wine.ProductID != 2 || wine.Inbound.Old != "0" || wine.Inbound.New != "2" ||
		wine.Closing.Old != "3" || wine.Closing.New != "4" {
		t.Fatalf("unexpected wine change: %+v", wine)
	}

	water := changes[1]
	if water.ProductID != 3 || water.Inbound.Old != "0" || water.Inbound.New != "" ||
		water.Closing.Old != "2" || water.Closing.New != "" {
		t.Fatalf("unexpected water change: %+v", water)
	}
}

func TestCorrectionHeaderChanges(t *testing.T) {
	old := countHeader{
		BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
		WaiterNames:  "Anna",
	}

	if change := correctionHeaderChanges(old, old); change != nil {
		t.Fatalf("unchanged header should be nil, got %+v", change)
	}

	moved := countHeader{
		BusinessDate: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
		WaiterNames:  "Anna",
	}
	change := correctionHeaderChanges(old, moved)
	if change == nil || change.BusinessDate.Old != "2026-12-07" || change.BusinessDate.New != "2026-12-08" {
		t.Fatalf("unexpected header change: %+v", change)
	}
}

func TestCountCorrectTemplateForWaiter(t *testing.T) {
	a := newTestApp(t)

	rec := httptest.NewRecorder()
	a.render(rec, 200, "count_correct", countCorrectData{
		Title:        "Correct stock count",
		Count:        db.GetStockCountRow{ID: 42, BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), WaiterNames: "Anna"},
		BusinessDate: "2026-12-07",
		WaiterNames:  "Anna",
		Products: []countEntryProduct{{
			ID: 7, Name: "Beer", Unit: productUnitPiece, Opening: "10", Inbound: "2", Sold: "3", Closing: "9",
		}},
	})

	body := rec.Body.String()
	if !strings.Contains(body, `name="password"`) {
		t.Fatal("password field missing")
	}
	if !strings.Contains(body, `name="reason"`) {
		t.Fatal("reason field missing")
	}
	if !strings.Contains(body, `name="inbound_7"`) {
		t.Fatal("quantity input missing")
	}
	if strings.Contains(body, `name="business_date"`) {
		t.Fatal("waiters must not see the business-date field")
	}
}

func TestCountCorrectTemplateForManager(t *testing.T) {
	a := newTestApp(t)

	rec := httptest.NewRecorder()
	a.render(rec, 200, "count_correct", countCorrectData{
		Title:           "Correct stock count",
		Count:           db.GetStockCountRow{ID: 42, BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), WaiterNames: "Anna"},
		CanChangeHeader: true,
		BusinessDate:    "2026-12-07",
		WaiterNames:     "Anna",
	})

	body := rec.Body.String()
	if !strings.Contains(body, `name="business_date"`) {
		t.Fatal("manager is missing the business-date field")
	}
	if !strings.Contains(body, `name="waiter_names"`) {
		t.Fatal("manager is missing the waiter-names field")
	}
}

func TestCountTemplateShowsCorrectionHistory(t *testing.T) {
	a := newTestApp(t)

	rec := httptest.NewRecorder()
	a.render(rec, 200, "count", countDetailData{
		Title: "Stock count",
		Count: db.GetStockCountRow{ID: 42, BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), WaiterNames: "Anna"},
		Lines: []db.ListStockCountLinesRow{},
		Corrections: []countCorrection{{
			CorrectedByName: "Bela",
			CorrectedAt:     time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC),
			Reason:          "miscounted",
			Log: correctionLog{Lines: []correctionLineChange{{
				ProductID: 7,
				Name:      "Beer",
				Inbound:   correctionValue{Old: "0", New: "2"},
				Closing:   correctionValue{Old: "10", New: "9"},
			}}},
		}},
	})

	body := rec.Body.String()
	if !strings.Contains(body, "Javítási előzmények") {
		t.Fatal("correction history heading missing")
	}
	if !strings.Contains(body, "Bela") || !strings.Contains(body, "miscounted") {
		t.Fatal("correction author or reason missing")
	}
	if !strings.Contains(body, "Beer") || !strings.Contains(body, "10 &rarr; 9") {
		t.Fatal("correction diff missing")
	}
}

// The correction transaction is tested against a real database because the
// behaviour under test is the interaction of locking, the date window, and the
// append-only audit row. It rolls back and skips without TEST_DATABASE_URL.
func TestApplyCountCorrectionIntegration(t *testing.T) {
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
	passwordHash, err := auth.HashPassword("correct horse battery")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	userID, err := q.CreateUser(ctx, db.CreateUserParams{
		Username:     "correct-test-" + time.Now().Format("150405.000000000"),
		DisplayName:  "Correct Test",
		Role:         "waiter",
		PasswordHash: passwordHash,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	beer, err := q.CreateProduct(ctx, db.CreateProductParams{
		Name:         "Correct Beer " + time.Now().Format("150405.000000000"),
		Unit:         productUnitPiece,
		PricePerUnit: "500",
		InitialStock: "10",
	})
	if err != nil {
		t.Fatalf("create product: %v", err)
	}
	wine, err := q.CreateProduct(ctx, db.CreateProductParams{
		Name:         "Correct Wine " + time.Now().Format("150405.000000000") + "x",
		Unit:         productUnitLiter,
		PricePerUnit: "3000",
		InitialStock: "4",
	})
	if err != nil {
		t.Fatalf("create product: %v", err)
	}
	untouched, err := q.CreateProduct(ctx, db.CreateProductParams{
		Name:         "Correct Untouched " + time.Now().Format("150405.000000000") + "y",
		Unit:         productUnitPiece,
		PricePerUnit: "100",
		InitialStock: "7",
	})
	if err != nil {
		t.Fatalf("create product: %v", err)
	}

	newCount := func(day int) int64 {
		t.Helper()
		id, err := q.CreateStockCount(ctx, db.CreateStockCountParams{
			BusinessDate: time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC),
			WaiterNames:  "Anna",
			CreatedBy:    userID,
		})
		if err != nil {
			t.Fatalf("create count: %v", err)
		}
		return id
	}
	submit := func(id int64) {
		t.Helper()
		if _, err := q.SubmitStockCount(ctx, db.SubmitStockCountParams{
			ID: id, SubmittedBy: sql.NullInt64{Int64: userID, Valid: true},
		}); err != nil {
			t.Fatalf("submit %d: %v", id, err)
		}
	}

	prevID := newCount(7)
	if err := q.InsertStockCountLine(ctx, db.InsertStockCountLineParams{
		CountID: prevID, ProductID: beer, Inbound: "0", Closing: "8",
	}); err != nil {
		t.Fatalf("insert prev line: %v", err)
	}
	submit(prevID)

	targetID := newCount(9)
	if err := q.InsertStockCountLine(ctx, db.InsertStockCountLineParams{
		CountID: targetID, ProductID: beer, Inbound: "0", Closing: "6",
	}); err != nil {
		t.Fatalf("insert target line: %v", err)
	}
	if err := q.InsertStockCountLine(ctx, db.InsertStockCountLineParams{
		CountID: targetID, ProductID: wine, Inbound: "0", Closing: "2",
	}); err != nil {
		t.Fatalf("insert target wine: %v", err)
	}
	if err := q.InsertUntouchedStockCountLine(ctx, db.InsertUntouchedStockCountLineParams{
		CountID: targetID, ProductID: untouched,
	}); err != nil {
		t.Fatalf("insert untouched line: %v", err)
	}
	submit(targetID)

	nextID := newCount(10)
	if err := q.InsertStockCountLine(ctx, db.InsertStockCountLineParams{
		CountID: nextID, ProductID: beer, Inbound: "0", Closing: "6",
	}); err != nil {
		t.Fatalf("insert next line: %v", err)
	}
	submit(nextID)

	now := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)

	// Wrong password writes nothing.
	err = verifyCorrectionPassword(ctx, q, userID, "wrong")
	if !errors.Is(err, errInvalidCorrectionPassword) {
		t.Fatalf("want invalid password, got %v", err)
	}
	if err := verifyCorrectionPassword(ctx, q, userID, "correct horse battery"); err != nil {
		t.Fatalf("correct password rejected: %v", err)
	}

	// Quantity correction on the middle count. The untouched wine row on the
	// previous count must survive; only lines that already exist are touched.
	err = applyCountCorrection(ctx, q, targetID, correctionInput{
		Header: countHeader{
			BusinessDate: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
			WaiterNames:  "Anna",
		},
		Lines: []countLineInput{
			{ProductID: beer, Inbound: "1", Closing: "5"},
			{ProductID: wine, Inbound: "0", Closing: "2"},
		},
		Reason:      "miscounted the beer crate",
		CorrectedBy: userID,
		Now:         now,
	})
	if err != nil {
		t.Fatalf("apply correction: %v", err)
	}

	lines, err := q.ListStockCountLines(ctx, targetID)
	if err != nil {
		t.Fatalf("list lines: %v", err)
	}
	for _, line := range lines {
		if line.ProductID == beer {
			if line.Inbound != "1.000" || line.Closing != "5.000" {
				t.Fatalf("beer not corrected: %+v", line)
			}
			if !sameQuantity(line.PricePerUnit, "500") {
				t.Fatalf("price snapshot changed: %s", line.PricePerUnit)
			}
		}
		if line.ProductID == untouched {
			if line.Inbound != "" || line.Closing != "" {
				t.Fatalf("untouched line gained values: %+v", line)
			}
		}
	}

	corrections, err := loadCountCorrections(ctx, q, targetID)
	if err != nil {
		t.Fatalf("load corrections: %v", err)
	}
	if len(corrections) != 1 {
		t.Fatalf("want 1 correction, got %d", len(corrections))
	}
	if corrections[0].Reason != "miscounted the beer crate" {
		t.Fatalf("reason not stored: %+v", corrections[0])
	}
	if len(corrections[0].Log.Lines) != 1 || corrections[0].Log.Lines[0].ProductID != beer {
		t.Fatalf("unexpected audit lines: %+v", corrections[0].Log.Lines)
	}

	// Correcting an earlier closing cascades into the next count's opening.
	lines, err = q.ListStockCountLines(ctx, nextID)
	if err != nil {
		t.Fatalf("next lines: %v", err)
	}
	for _, line := range lines {
		if line.ProductID == beer && line.Opening != "5.000" {
			t.Fatalf("later count opening did not follow correction, got %s", line.Opening)
		}
	}

	// The middle count may not move onto the previous date.
	err = applyCountCorrection(ctx, q, targetID, correctionInput{
		Header: countHeader{
			BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
			WaiterNames:  "Anna",
		},
		Lines:       []countLineInput{{ProductID: beer, Inbound: "1", Closing: "5"}},
		CorrectedBy: userID,
		Now:         now,
	})
	var dateProblem correctionDateError
	if !errors.As(err, &dateProblem) {
		t.Fatalf("want date rejection, got %v", err)
	}

	// Moving within the window is allowed.
	if err := applyCountCorrection(ctx, q, targetID, correctionInput{
		Header: countHeader{
			BusinessDate: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
			WaiterNames:  "Anna",
		},
		Lines:       []countLineInput{{ProductID: beer, Inbound: "1", Closing: "5"}},
		CorrectedBy: userID,
		Now:         now,
	}); err != nil {
		t.Fatalf("in-window move rejected: %v", err)
	}

	// A draft is not correctable.
	draftID := newCount(11)
	err = applyCountCorrection(ctx, q, draftID, correctionInput{
		Lines:       []countLineInput{{ProductID: beer, Inbound: "0", Closing: "1"}},
		CorrectedBy: userID,
		Now:         now,
	})
	if !errors.Is(err, errCountNotSubmitted) {
		t.Fatalf("want not-submitted, got %v", err)
	}
}
