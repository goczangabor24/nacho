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

func sampleExportCounts() []exportCount {
	submittedAt := time.Date(2026, 12, 7, 22, 1, 3, 0, time.UTC)
	submittedBy := "Gabor"
	inbound := "0"
	sold := "3"
	closing := "7"
	lineSum := "3150"
	return []exportCount{{
		ID:              16,
		BusinessDate:    "2026-12-07",
		WaiterNames:     "=HYPERLINK(\"http://evil\")",
		EnteredBy:       "Anna",
		SubmittedBy:     &submittedBy,
		SubmittedAt:     &submittedAt,
		Total:           "3150",
		CorrectionCount: 1,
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
	}}
}

func TestWriteExportCSV(t *testing.T) {
	rec := httptest.NewRecorder()
	writeExportCSV(rec, sampleExportCounts())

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
	writeExportJSON(rec, sampleExportCounts())

	var document exportDocument
	if err := json.Unmarshal(rec.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if len(document.Counts) != 1 || len(document.Counts[0].Lines) != 2 {
		t.Fatalf("unexpected shape: %+v", document)
	}
	line := document.Counts[0].Lines[1]
	if line.Inbound != nil || line.Sold != nil || line.Closing != nil || line.LineSum != nil {
		t.Fatalf("untouched measurements must be null: %+v", line)
	}
	if line.Opening != "4" || line.PricePerUnit != "3000" {
		t.Fatalf("opening or price missing: %+v", line)
	}
	if document.Counts[0].Corrections != nil {
		t.Fatal("all-history export must omit the full correction log")
	}
	if document.GeneratedAt.IsZero() {
		t.Fatal("generated_at missing")
	}
}

func TestWriteExportSetsHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	writeExport(rec, exportCSV, sampleExportCounts(), "stock-count-2026-12-07")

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

func TestParseExportRange(t *testing.T) {
	tests := []struct {
		name    string
		query   string
		wantErr bool
	}{
		{name: "empty"},
		{name: "both", query: "?from=2026-12-01&to=2026-12-31"},
		{name: "from only", query: "?from=2026-12-01"},
		{name: "to only", query: "?to=2026-12-31"},
		{name: "bad from", query: "?from=01-12-2026", wantErr: true},
		{name: "bad to", query: "?to=yesterday", wantErr: true},
		{name: "reversed", query: "?from=2026-12-31&to=2026-12-01", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/counts/export.csv"+tc.query, nil)
			_, _, message := parseExportRange(r)
			if tc.wantErr && message == "" {
				t.Fatal("expected an error message")
			}
			if !tc.wantErr && message != "" {
				t.Fatalf("unexpected error: %s", message)
			}
		})
	}
}

func TestExportRangeSuffix(t *testing.T) {
	from := sql.NullTime{Time: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Valid: true}
	to := sql.NullTime{Time: time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC), Valid: true}

	if got := exportRangeSuffix(sql.NullTime{}, sql.NullTime{}); got != "" {
		t.Fatalf("empty suffix: %q", got)
	}
	if got := exportRangeSuffix(from, sql.NullTime{}); got != "-from-2026-12-01" {
		t.Fatalf("from suffix: %q", got)
	}
	if got := exportRangeSuffix(sql.NullTime{}, to); got != "-to-2026-12-31" {
		t.Fatalf("to suffix: %q", got)
	}
	if got := exportRangeSuffix(from, to); got != "-2026-12-01-to-2026-12-31" {
		t.Fatalf("range suffix: %q", got)
	}
}

func TestBuildExportCountsGroupsRows(t *testing.T) {
	submitted := sql.NullTime{Time: time.Date(2026, 12, 7, 22, 0, 0, 0, time.UTC), Valid: true}
	rows := []db.ListSubmittedStockCountsForExportRow{
		{
			CountID: 10, BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
			WaiterNames: "Anna", SubmittedAt: submitted, CreatedByName: "Gabor",
			SubmittedByName: sql.NullString{String: "Gabor", Valid: true},
			ProductID:       1, Name: "Beer", Unit: productUnitPiece,
			Inbound: "0.000", Closing: "5.000", PricePerUnit: "500",
			Opening: "10.000", Sold: "5.000", LineSum: "2500.000", CountTotal: "2500.000",
		},
		{
			CountID: 10, BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
			WaiterNames: "Anna", SubmittedAt: submitted, CreatedByName: "Gabor",
			SubmittedByName: sql.NullString{String: "Gabor", Valid: true},
			ProductID:       2, Name: "Wine", Unit: productUnitLiter,
			Inbound: "", Closing: "", PricePerUnit: "3000",
			Opening: "4.000", Sold: "", LineSum: "", CountTotal: "2500.000",
		},
		{
			CountID: 11, BusinessDate: time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
			WaiterNames: "Bela", SubmittedAt: submitted, CreatedByName: "Bela",
			ProductID: 1, Name: "Beer", Unit: productUnitPiece,
			Inbound: "0.000", Closing: "3.000", PricePerUnit: "500",
			Opening: "5.000", Sold: "2.000", LineSum: "1000.000", CountTotal: "1000.000",
		},
	}

	counts := buildExportCounts(rows)
	if len(counts) != 2 {
		t.Fatalf("want 2 counts, got %d", len(counts))
	}
	if counts[0].Total != "2500" || counts[1].Total != "1000" {
		t.Fatalf("totals not formatted: %q %q", counts[0].Total, counts[1].Total)
	}
	if counts[0].Lines[1].Sold != nil {
		t.Fatalf("blank sold must stay nil: %+v", counts[0].Lines[1])
	}
	if counts[0].BusinessDate != "2026-12-07" {
		t.Fatalf("business date not formatted: %q", counts[0].BusinessDate)
	}
}

func TestCountsTemplateShowsExportLinksForManagers(t *testing.T) {
	a := newTestApp(t)

	rec := httptest.NewRecorder()
	a.render(rec, 200, "counts", countsData{
		Title:     "Stock counts",
		CanExport: true,
		Counts:    []db.ListStockCountsRow{},
	})
	body := rec.Body.String()
	if !strings.Contains(body, `href="/counts/export.csv"`) || !strings.Contains(body, `href="/counts/export.json"`) {
		t.Fatal("manager is missing the history export links")
	}

	rec = httptest.NewRecorder()
	a.render(rec, 200, "counts", countsData{Title: "Stock counts", Counts: []db.ListStockCountsRow{}})
	body = rec.Body.String()
	if strings.Contains(body, `href="/counts/export.csv"`) || strings.Contains(body, `href="/counts/export.json"`) {
		t.Fatal("waiters must not see the history export links")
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
		t.Fatal("waiters must not see the per-count export links")
	}
}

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
	submit(9, "3")

	if _, err := q.InsertStockCountCorrection(ctx, db.InsertStockCountCorrectionParams{
		CountID:     first,
		CorrectedBy: userID,
		Changes:     json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("insert correction: %v", err)
	}

	// The test database may already hold counts from manual testing, so only
	// look at the rows for this test's own products.
	ours := func(rows []db.ListSubmittedStockCountsForExportRow) []db.ListSubmittedStockCountsForExportRow {
		kept := make([]db.ListSubmittedStockCountsForExportRow, 0, len(rows))
		for _, row := range rows {
			if row.ProductID == beer || row.ProductID == wine {
				kept = append(kept, row)
			}
		}
		return kept
	}

	all, err := q.ListSubmittedStockCountsForExport(ctx, db.ListSubmittedStockCountsForExportParams{})
	if err != nil {
		t.Fatalf("export rows: %v", err)
	}
	all = ours(all)
	if len(all) != 4 {
		t.Fatalf("want 4 rows (two products over two counts), got %d: %+v", len(all), all)
	}

	if all[0].Name != "Export Beer "+stamp || !sameQuantity(all[0].Opening, "10") ||
		!sameQuantity(all[0].Sold, "5") || !sameQuantity(all[0].LineSum, "2500") ||
		!sameQuantity(all[0].CountTotal, "2500") || all[0].CorrectionCount != 1 {
		t.Fatalf("unexpected first row: %+v", all[0])
	}
	if all[1].ProductID != wine || all[1].Sold != "" || all[1].LineSum != "" {
		t.Fatalf("untouched line must stay blank: %+v", all[1])
	}
	if all[2].CountID == first || !sameQuantity(all[2].Opening, "5") || !sameQuantity(all[2].Sold, "2") {
		t.Fatalf("second count must derive from the first closing: %+v", all[2])
	}

	onlySecond, err := q.ListSubmittedStockCountsForExport(ctx, db.ListSubmittedStockCountsForExportParams{
		FromDate: sql.NullTime{Time: time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC), Valid: true},
	})
	if err != nil {
		t.Fatalf("filtered rows: %v", err)
	}
	onlySecond = ours(onlySecond)
	if len(onlySecond) != 2 {
		t.Fatalf("want 2 rows after the from filter, got %d", len(onlySecond))
	}
	for _, row := range onlySecond {
		if row.BusinessDate.Day() != 9 {
			t.Fatalf("from filter leaked an earlier count: %+v", row)
		}
	}

	oneCount, err := q.ListSubmittedStockCountsForExport(ctx, db.ListSubmittedStockCountsForExportParams{
		CountID: sql.NullInt64{Int64: first, Valid: true},
	})
	if err != nil {
		t.Fatalf("single-count rows: %v", err)
	}
	if len(oneCount) != 2 || oneCount[0].CountID != first || oneCount[1].CountID != first {
		t.Fatalf("count filter returned the wrong rows: %+v", oneCount)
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
	var document exportDocument
	if err := json.Unmarshal(rec.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if len(document.Counts) != 1 || len(document.Counts[0].Corrections) != 1 {
		t.Fatalf("single-count json must carry the correction log: %+v", document.Counts)
	}
	if len(document.Counts[0].Lines) != 1 || *document.Counts[0].Lines[0].Sold != "5" {
		t.Fatalf("unexpected json lines: %+v", document.Counts[0].Lines)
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

func TestExportTotalMatchesPage(t *testing.T) {
	if got := exportTotal(""); got != "0" {
		t.Fatalf("an all-untouched count must total 0, got %q", got)
	}
	if got := exportTotal("2500.000"); got != "2500" {
		t.Fatalf("total not formatted: %q", got)
	}
}
