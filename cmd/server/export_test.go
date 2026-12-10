package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/gaborgoczan/nacho/internal/auth"
	"github.com/gaborgoczan/nacho/internal/db"
)

func sampleExportCount() exportCount {
	submittedAt := time.Date(2026, 12, 7, 22, 1, 3, 0, time.UTC)
	submittedBy := "Gabor"
	inbound := "0"
	sold := "3"
	closing := "7"
	lineSum := "3150"
	return exportCount{
		ID:              16,
		BusinessDate:    "2026-12-07",
		WaiterNames:     "=HYPERLINK(\"http://evil\")",
		EnteredBy:       "Anna",
		SubmittedBy:     &submittedBy,
		SubmittedAt:     &submittedAt,
		Total:           "3150",
		CorrectionCount: 1,
		Corrections:     []exportCorrection{},
		Lines: []exportLine{{
			ProductID:    46,
			Product:      "Sör, \"special\" 0,5",
			Unit:         productUnitPiece,
			Opening:      "10",
			Inbound:      &inbound,
			Sold:         &sold,
			Closing:      &closing,
			PricePerUnit: "1050",
			LineSum:      &lineSum,
		}, {
			ProductID:    47,
			Product:      "-Danger",
			Unit:         productUnitLiter,
			Opening:      "4",
			PricePerUnit: "3000",
		}},
	}
}

func TestWriteExportCSV(t *testing.T) {
	rec := httptest.NewRecorder()
	writeExportCSV(rec, sampleExportCount())

	body := rec.Body.Bytes()
	if !bytes.HasPrefix(body, []byte("\xEF\xBB\xBF")) {
		t.Fatal("CSV must start with a UTF-8 BOM")
	}

	reader := csv.NewReader(bytes.NewReader(body[3:]))
	records, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("read csv: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("want header plus two rows, got %d", len(records))
	}
	if strings.Join(records[0], ",") != strings.Join(exportCSVHeader, ",") {
		t.Fatalf("unexpected header: %v", records[0])
	}

	row := records[1]
	if row[1] != `'=HYPERLINK("http://evil")` {
		t.Fatalf("formula-leading text was not neutralised: %q", row[1])
	}
	if row[5] != `Sör, "special" 0,5` {
		t.Fatalf("comma/quote product name was not preserved: %q", row[5])
	}
	if row[8] != "0" || row[9] != "3" || row[10] != "7" {
		t.Fatalf("unexpected quantities: %v", row[8:11])
	}
	if row[14] != "1" {
		t.Fatalf("correction count missing: %q", row[14])
	}

	untouched := records[2]
	if untouched[8] != "" || untouched[9] != "" || untouched[10] != "" || untouched[12] != "" {
		t.Fatalf("untouched values must stay blank: %v", untouched[8:13])
	}
	if untouched[5] != "'-Danger" {
		t.Fatalf("formula-leading product name was not neutralised: %q", untouched[5])
	}
}

func TestWriteExportJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	writeExportJSON(rec, sampleExportCount())

	var count exportCount
	if err := json.Unmarshal(rec.Body.Bytes(), &count); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if count.ID != 16 || len(count.Lines) != 2 {
		t.Fatalf("unexpected shape: %+v", count)
	}
	line := count.Lines[1]
	if line.Inbound != nil || line.Sold != nil || line.Closing != nil || line.LineSum != nil {
		t.Fatalf("untouched measurements must be null: %+v", line)
	}
	if line.Opening != "4" || line.PricePerUnit != "3000" {
		t.Fatalf("opening or price missing: %+v", line)
	}
	if count.Corrections == nil {
		t.Fatal("corrections must encode as an empty list, not null")
	}
}

func TestWriteExportSetsHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	writeExport(rec, exportCSV, sampleExportCount(), "stock-count-2026-12-07")

	header := rec.Header()
	if got := header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type: %q", got)
	}
	if got := header.Get("Content-Disposition"); !strings.Contains(got, `stock-count-2026-12-07.csv`) {
		t.Fatalf("Content-Disposition: %q", got)
	}
	if got := header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control: %q", got)
	}
}

func TestBuildExportCount(t *testing.T) {
	submitted := sql.NullTime{Time: time.Date(2026, 12, 7, 22, 0, 0, 0, time.UTC), Valid: true}
	header := db.GetStockCountRow{
		ID:              10,
		BusinessDate:    time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
		WaiterNames:     "Anna",
		CreatedByName:   "Gabor",
		SubmittedByName: sql.NullString{String: "Gabor", Valid: true},
		SubmittedAt:     submitted,
	}
	rows := []db.ListStockCountExportLinesRow{
		{
			CountID: 10, ProductID: 1, Name: "Beer", Unit: productUnitPiece,
			Inbound: "0.000", Closing: "5.000", PricePerUnit: "500",
			Opening: "10.000", Sold: "5.000", LineSum: "2500.000", CountTotal: "2500.000",
			CorrectionCount: 2,
		},
		{
			CountID: 10, ProductID: 2, Name: "Wine", Unit: productUnitLiter,
			Inbound: "", Closing: "", PricePerUnit: "3000",
			Opening: "4.000", Sold: "", LineSum: "", CountTotal: "2500.000",
			CorrectionCount: 2,
		},
	}

	count := buildExportCount(rows, header)
	if count.ID != 10 || count.BusinessDate != "2026-12-07" || count.WaiterNames != "Anna" {
		t.Fatalf("header fields missing: %+v", count)
	}
	if count.EnteredBy != "Gabor" || count.SubmittedBy == nil || *count.SubmittedBy != "Gabor" {
		t.Fatalf("people fields missing: %+v", count)
	}
	if count.Total != "2500" || count.CorrectionCount != 2 {
		t.Fatalf("total/correction count: %+v", count)
	}
	if count.Lines[0].Opening != "10" || *count.Lines[0].Sold != "5" {
		t.Fatalf("derived values not formatted: %+v", count.Lines[0])
	}
	if count.Lines[1].Sold != nil || count.Lines[1].LineSum != nil {
		t.Fatalf("untouched line must keep null measurements: %+v", count.Lines[1])
	}
}

func TestBuildExportCountWithoutLines(t *testing.T) {
	header := db.GetStockCountRow{
		ID:            11,
		BusinessDate:  time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
		WaiterNames:   "Bela",
		CreatedByName: "Bela",
	}

	count := buildExportCount(nil, header)
	if count.ID != 11 || len(count.Lines) != 0 {
		t.Fatalf("an empty count must still export: %+v", count)
	}
	if count.Total != "0" {
		t.Fatalf("empty count total: %q", count.Total)
	}
	if count.SubmittedBy != nil || count.SubmittedAt != nil {
		t.Fatalf("missing submitted fields must be null: %+v", count)
	}
}

func TestExportTotalMatchesPage(t *testing.T) {
	if got := exportTotal(""); got != "0" {
		t.Fatalf("an all-untouched count must total 0, got %q", got)
	}
	if got := exportTotal("2500.000"); got != "2500" {
		t.Fatalf("total not formatted: %q", got)
	}
}

func TestCountTemplateShowsExportLinksForManagers(t *testing.T) {
	a := newTestApp(t)
	count := db.GetStockCountRow{ID: 42, BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), WaiterNames: "Anna"}

	rec := httptest.NewRecorder()
	a.render(rec, 200, "count", countDetailData{
		Title:     "Stock count",
		Count:     count,
		CanExport: true,
		Lines:     []db.ListStockCountLinesRow{},
	})
	body := rec.Body.String()
	if !strings.Contains(body, `href="/counts/42/export.csv"`) || !strings.Contains(body, `href="/counts/42/export.json"`) {
		t.Fatal("manager is missing the per-count export links")
	}

	rec = httptest.NewRecorder()
	a.render(rec, 200, "count", countDetailData{
		Title: "Stock count",
		Count: count,
		Lines: []db.ListStockCountLinesRow{},
	})
	body = rec.Body.String()
	if strings.Contains(body, `/export.csv`) || strings.Contains(body, `/export.json`) {
		t.Fatal("waiters must not see the export links")
	}
}

// The export query is tested against a real database because the behaviour
// under test is the opening chain and the correction count. It rolls back and
// skips without TEST_DATABASE_URL.
func TestExportQueryIntegration(t *testing.T) {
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
	stamp := time.Now().Format("150405.000000000")
	userID, err := q.CreateUser(ctx, db.CreateUserParams{
		Username:     "export-test-" + stamp,
		DisplayName:  "Export Test",
		Role:         auth.RoleWaiter,
		PasswordHash: "not-a-real-hash",
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	beer, err := q.CreateProduct(ctx, db.CreateProductParams{
		Name:         "Export Beer " + stamp,
		Unit:         productUnitPiece,
		PricePerUnit: "500",
		InitialStock: "10",
	})
	if err != nil {
		t.Fatalf("create beer: %v", err)
	}
	wine, err := q.CreateProduct(ctx, db.CreateProductParams{
		Name:         "Export Wine " + stamp,
		Unit:         productUnitLiter,
		PricePerUnit: "3000",
		InitialStock: "4",
	})
	if err != nil {
		t.Fatalf("create wine: %v", err)
	}

	submit := func(day int, beerClosing string) int64 {
		t.Helper()
		id, err := q.CreateStockCount(ctx, db.CreateStockCountParams{
			BusinessDate: time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC),
			WaiterNames:  "Anna",
			CreatedBy:    userID,
		})
		if err != nil {
			t.Fatalf("create count: %v", err)
		}
		if err := q.InsertStockCountLine(ctx, db.InsertStockCountLineParams{
			CountID: id, ProductID: beer, Inbound: "0", Closing: beerClosing,
		}); err != nil {
			t.Fatalf("insert beer line: %v", err)
		}
		if err := q.InsertUntouchedStockCountLine(ctx, db.InsertUntouchedStockCountLineParams{
			CountID: id, ProductID: wine,
		}); err != nil {
			t.Fatalf("insert untouched wine line: %v", err)
		}
		if _, err := q.SubmitStockCount(ctx, db.SubmitStockCountParams{
			ID: id, SubmittedBy: sql.NullInt64{Int64: userID, Valid: true},
		}); err != nil {
			t.Fatalf("submit count: %v", err)
		}
		return id
	}

	first := submit(7, "5")
	second := submit(9, "3")

	if _, err := q.InsertStockCountCorrection(ctx, db.InsertStockCountCorrectionParams{
		CountID:     first,
		CorrectedBy: userID,
		Changes:     json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("insert correction: %v", err)
	}

	firstRows, err := q.ListStockCountExportLines(ctx, first)
	if err != nil {
		t.Fatalf("first count rows: %v", err)
	}
	if len(firstRows) != 2 {
		t.Fatalf("want 2 rows, got %d: %+v", len(firstRows), firstRows)
	}
	// Ordered by product name: "Export Beer …" before "Export Wine …".
	if firstRows[0].ProductID != beer || !sameQuantity(firstRows[0].Opening, "10") ||
		!sameQuantity(firstRows[0].Sold, "5") || !sameQuantity(firstRows[0].LineSum, "2500") ||
		!sameQuantity(firstRows[0].CountTotal, "2500") || firstRows[0].CorrectionCount != 1 {
		t.Fatalf("unexpected beer row: %+v", firstRows[0])
	}
	if firstRows[1].ProductID != wine || firstRows[1].Sold != "" || firstRows[1].LineSum != "" {
		t.Fatalf("untouched line must stay blank: %+v", firstRows[1])
	}

	secondRows, err := q.ListStockCountExportLines(ctx, second)
	if err != nil {
		t.Fatalf("second count rows: %v", err)
	}
	if len(secondRows) != 2 || secondRows[0].ProductID != beer {
		t.Fatalf("unexpected second rows: %+v", secondRows)
	}
	if !sameQuantity(secondRows[0].Opening, "5") || !sameQuantity(secondRows[0].Sold, "2") {
		t.Fatalf("second count must derive from the first closing: %+v", secondRows[0])
	}
	if secondRows[0].CorrectionCount != 0 {
		t.Fatalf("correction counts must stay per count: %+v", secondRows[0])
	}

	draftID, err := q.CreateStockCount(ctx, db.CreateStockCountParams{
		BusinessDate: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
		WaiterNames:  "Anna",
		CreatedBy:    userID,
	})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if err := q.InsertStockCountLine(ctx, db.InsertStockCountLineParams{
		CountID: draftID, ProductID: beer, Inbound: "0", Closing: "1",
	}); err != nil {
		t.Fatalf("insert draft line: %v", err)
	}
	draftRows, err := q.ListStockCountExportLines(ctx, draftID)
	if err != nil {
		t.Fatalf("draft rows: %v", err)
	}
	if len(draftRows) != 0 {
		t.Fatalf("drafts must not be exportable: %+v", draftRows)
	}
}

// The HTTP handlers are tested against a real database because they combine the
// stored count, the derived query, and the correction log. It rolls back and
// skips without TEST_DATABASE_URL.
func TestExportHandlersIntegration(t *testing.T) {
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
	stamp := time.Now().Format("150405.000000000")
	userID, err := q.CreateUser(ctx, db.CreateUserParams{
		Username:     "export-http-" + stamp,
		DisplayName:  "Export HTTP",
		Role:         auth.RoleManager,
		PasswordHash: "not-a-real-hash",
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	productName := "Export HTTP Beer " + stamp
	product, err := q.CreateProduct(ctx, db.CreateProductParams{
		Name:         productName,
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
		CountID: countID, ProductID: product, Inbound: "0", Closing: "5",
	}); err != nil {
		t.Fatalf("insert line: %v", err)
	}
	if _, err := q.SubmitStockCount(ctx, db.SubmitStockCountParams{
		ID: countID, SubmittedBy: sql.NullInt64{Int64: userID, Valid: true},
	}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if _, err := q.InsertStockCountCorrection(ctx, db.InsertStockCountCorrectionParams{
		CountID:     countID,
		CorrectedBy: userID,
		Reason:      sql.NullString{String: "miscounted", Valid: true},
		Changes:     json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("insert correction: %v", err)
	}

	a := &app{queries: q}
	session := auth.Session{UserID: userID, DisplayName: "Export HTTP", Role: auth.RoleManager}
	request := func(target string, id int64) *http.Request {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.SetPathValue("id", strconv.FormatInt(id, 10))
		return r.WithContext(withSession(r.Context(), session))
	}

	rec := httptest.NewRecorder()
	a.countExportCSV(rec, request("/counts/1/export.csv", countID))
	if rec.Code != http.StatusOK {
		t.Fatalf("csv status: %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.Contains(got, "stock-count-2026-12-07.csv") {
		t.Fatalf("csv filename: %q", got)
	}
	records, err := csv.NewReader(bytes.NewReader(rec.Body.Bytes()[3:])).ReadAll()
	if err != nil {
		t.Fatalf("read csv: %v", err)
	}
	if len(records) != 2 || records[1][5] != productName {
		t.Fatalf("unexpected csv rows: %v", records)
	}

	rec = httptest.NewRecorder()
	a.countExportJSON(rec, request("/counts/1/export.json", countID))
	if rec.Code != http.StatusOK {
		t.Fatalf("json status: %d %s", rec.Code, rec.Body.String())
	}
	var document exportCount
	if err := json.Unmarshal(rec.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if len(document.Corrections) != 1 || document.Corrections[0].Reason == nil ||
		*document.Corrections[0].Reason != "miscounted" {
		t.Fatalf("json must carry the correction log: %+v", document.Corrections)
	}
	if len(document.Lines) != 1 || document.Lines[0].Sold == nil || *document.Lines[0].Sold != "5" {
		t.Fatalf("unexpected json lines: %+v", document.Lines)
	}

	draftID, err := q.CreateStockCount(ctx, db.CreateStockCountParams{
		BusinessDate: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
		WaiterNames:  "Anna",
		CreatedBy:    userID,
	})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}

	rec = httptest.NewRecorder()
	a.countExportCSV(rec, request("/counts/1/export.csv", draftID))
	if rec.Code != http.StatusConflict {
		t.Fatalf("draft export must be rejected: %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	a.countExportCSV(rec, request("/counts/1/export.csv", 9_999_999))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown count must be 404: %d", rec.Code)
	}
}
