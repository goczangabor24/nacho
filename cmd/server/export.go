package main

import (
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gaborgoczan/nacho/internal/db"
)

const (
	exportCSV  = "csv"
	exportJSON = "json"
)

var exportCSVHeader = []string{
	"business_date",
	"waiter_names",
	"entered_by",
	"submitted_by",
	"submitted_at",
	"product",
	"unit",
	"opening",
	"inbound",
	"sold",
	"closing",
	"price_per_unit",
	"line_sum",
	"count_total",
	"correction_count",
}

type exportLine struct {
	ProductID    int64   `json:"product_id"`
	Product      string  `json:"product"`
	Unit         string  `json:"unit"`
	Opening      string  `json:"opening"`
	Inbound      *string `json:"inbound"`
	Sold         *string `json:"sold"`
	Closing      *string `json:"closing"`
	PricePerUnit string  `json:"price_per_unit"`
	LineSum      *string `json:"line_sum"`
}

type exportCorrection struct {
	CorrectedBy string        `json:"corrected_by"`
	CorrectedAt time.Time     `json:"corrected_at"`
	Reason      *string       `json:"reason"`
	Changes     correctionLog `json:"changes"`
}

type exportCount struct {
	ID              int64              `json:"id"`
	BusinessDate    string             `json:"business_date"`
	WaiterNames     string             `json:"waiter_names"`
	EnteredBy       string             `json:"entered_by"`
	SubmittedBy     *string            `json:"submitted_by"`
	SubmittedAt     *time.Time         `json:"submitted_at"`
	Total           string             `json:"total"`
	CorrectionCount int64              `json:"correction_count"`
	Corrections     []exportCorrection `json:"corrections,omitempty"`
	Lines           []exportLine       `json:"lines"`
}

type exportDocument struct {
	GeneratedAt time.Time     `json:"generated_at"`
	Counts      []exportCount `json:"counts"`
}

func (a *app) countsExportCSV(w http.ResponseWriter, r *http.Request) {
	a.exportCounts(w, r, exportCSV)
}

func (a *app) countsExportJSON(w http.ResponseWriter, r *http.Request) {
	a.exportCounts(w, r, exportJSON)
}

// exportCounts writes every submitted count, optionally limited by inclusive
// business-date bounds.
func (a *app) exportCounts(w http.ResponseWriter, r *http.Request, format string) {
	from, to, message := parseExportRange(r)
	if message != "" {
		http.Error(w, message, http.StatusBadRequest)
		return
	}

	rows, err := a.queries.ListSubmittedStockCountsForExport(r.Context(), db.ListSubmittedStockCountsForExportParams{
		FromDate: from,
		ToDate:   to,
	})
	if err != nil {
		log.Printf("export: list submitted counts: %v", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	counts := buildExportCounts(rows)
	filename := "stock-counts" + exportRangeSuffix(from, to)
	writeExport(w, format, counts, filename)
}

func (a *app) countExportCSV(w http.ResponseWriter, r *http.Request) {
	a.exportCount(w, r, exportCSV)
}

func (a *app) countExportJSON(w http.ResponseWriter, r *http.Request) {
	a.exportCount(w, r, exportJSON)
}

// exportCount writes one submitted count, including its full correction log.
func (a *app) exportCount(w http.ResponseWriter, r *http.Request, format string) {
	count, ok := a.stockCountOr404(w, r)
	if !ok {
		return
	}
	if count.Status != "submitted" {
		http.Error(w, "Only submitted counts can be exported.", http.StatusConflict)
		return
	}

	rows, err := a.queries.ListSubmittedStockCountsForExport(r.Context(), db.ListSubmittedStockCountsForExportParams{
		CountID: sql.NullInt64{Int64: count.ID, Valid: true},
	})
	if err != nil {
		log.Printf("export: count %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	counts := buildExportCounts(rows)
	if len(counts) == 0 {
		// A submitted count normally has the full product roster. This keeps an
		// older, empty count exportable instead of returning an empty file.
		counts = []exportCount{exportCountFromHeader(count)}
	}

	corrections, err := loadCountCorrections(r.Context(), a.queries, count.ID)
	if err != nil {
		log.Printf("export: corrections %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	counts[0].Corrections = buildExportCorrections(corrections)

	writeExport(w, format, counts, "stock-count-"+count.BusinessDate.Format(businessDateLayout))
}

// buildExportCounts groups the flat query rows, which arrive ordered by
// business date and product name, into one object per count.
func buildExportCounts(rows []db.ListSubmittedStockCountsForExportRow) []exportCount {
	counts := make([]exportCount, 0)
	index := make(map[int64]int)

	for _, row := range rows {
		position, ok := index[row.CountID]
		if !ok {
			position = len(counts)
			index[row.CountID] = position
			counts = append(counts, exportCount{
				ID:              row.CountID,
				BusinessDate:    row.BusinessDate.Format(businessDateLayout),
				WaiterNames:     row.WaiterNames,
				EnteredBy:       row.CreatedByName,
				SubmittedBy:     optionalText(row.SubmittedByName),
				SubmittedAt:     optionalTime(row.SubmittedAt),
				Total:           exportTotal(row.CountTotal),
				CorrectionCount: row.CorrectionCount,
				Lines:           make([]exportLine, 0),
			})
		}
		line := exportLine{
			ProductID:    row.ProductID,
			Product:      row.Name,
			Unit:         row.Unit,
			Opening:      formatQuantity(row.Opening),
			Inbound:      optionalQuantity(row.Inbound),
			Sold:         optionalQuantity(row.Sold),
			Closing:      optionalQuantity(row.Closing),
			PricePerUnit: formatQuantity(row.PricePerUnit),
			LineSum:      optionalQuantity(row.LineSum),
		}
		counts[position].Lines = append(counts[position].Lines, line)
	}

	return counts
}

func exportCountFromHeader(count db.GetStockCountRow) exportCount {
	return exportCount{
		ID:           count.ID,
		BusinessDate: count.BusinessDate.Format(businessDateLayout),
		WaiterNames:  count.WaiterNames,
		EnteredBy:    count.CreatedByName,
		SubmittedBy:  optionalText(count.SubmittedByName),
		SubmittedAt:  optionalTime(count.SubmittedAt),
		Total:        "0",
		Lines:        make([]exportLine, 0),
	}
}

func buildExportCorrections(corrections []countCorrection) []exportCorrection {
	if len(corrections) == 0 {
		return nil
	}
	exported := make([]exportCorrection, 0, len(corrections))
	for _, correction := range corrections {
		exported = append(exported, exportCorrection{
			CorrectedBy: correction.CorrectedByName,
			CorrectedAt: correction.CorrectedAt,
			Reason:      optionalString(correction.Reason),
			Changes:     correction.Log,
		})
	}
	return exported
}

func parseExportRange(r *http.Request) (sql.NullTime, sql.NullTime, string) {
	var from, to sql.NullTime

	fromRaw := strings.TrimSpace(r.URL.Query().Get("from"))
	if fromRaw != "" {
		date, err := time.Parse(businessDateLayout, fromRaw)
		if err != nil {
			return from, to, "Enter the from date as YYYY-MM-DD."
		}
		from = sql.NullTime{Time: date, Valid: true}
	}

	toRaw := strings.TrimSpace(r.URL.Query().Get("to"))
	if toRaw != "" {
		date, err := time.Parse(businessDateLayout, toRaw)
		if err != nil {
			return from, to, "Enter the to date as YYYY-MM-DD."
		}
		to = sql.NullTime{Time: date, Valid: true}
	}

	if from.Valid && to.Valid && from.Time.After(to.Time) {
		return from, to, "The from date must not be later than the to date."
	}
	return from, to, ""
}

func exportRangeSuffix(from, to sql.NullTime) string {
	switch {
	case from.Valid && to.Valid:
		return "-" + from.Time.Format(businessDateLayout) + "-to-" + to.Time.Format(businessDateLayout)
	case from.Valid:
		return "-from-" + from.Time.Format(businessDateLayout)
	case to.Valid:
		return "-to-" + to.Time.Format(businessDateLayout)
	default:
		return ""
	}
}

func writeExport(w http.ResponseWriter, format string, counts []exportCount, filename string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename+"."+format))

	switch format {
	case exportCSV:
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		writeExportCSV(w, counts)
	case exportJSON:
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		writeExportJSON(w, counts)
	default:
		http.Error(w, "unsupported export format", http.StatusBadRequest)
	}
}

func writeExportCSV(w http.ResponseWriter, counts []exportCount) {
	// A UTF-8 BOM makes Excel open Hungarian names correctly when the file is
	// double-clicked. Other CSV readers ignore it.
	if _, err := w.Write([]byte("\xEF\xBB\xBF")); err != nil {
		return
	}

	writer := csv.NewWriter(w)
	if err := writer.Write(exportCSVHeader); err != nil {
		log.Printf("export: write csv header: %v", err)
		return
	}

	for _, count := range counts {
		for _, line := range count.Lines {
			record := []string{
				count.BusinessDate,
				csvText(count.WaiterNames),
				csvText(count.EnteredBy),
				csvText(derefText(count.SubmittedBy)),
				formatExportTime(count.SubmittedAt),
				csvText(line.Product),
				line.Unit,
				line.Opening,
				derefText(line.Inbound),
				derefText(line.Sold),
				derefText(line.Closing),
				line.PricePerUnit,
				derefText(line.LineSum),
				count.Total,
				strconv.FormatInt(count.CorrectionCount, 10),
			}
			if err := writer.Write(record); err != nil {
				log.Printf("export: write csv row: %v", err)
				return
			}
		}
	}

	writer.Flush()
	if err := writer.Error(); err != nil {
		log.Printf("export: flush csv: %v", err)
	}
}

func writeExportJSON(w http.ResponseWriter, counts []exportCount) {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(exportDocument{
		GeneratedAt: time.Now().UTC(),
		Counts:      counts,
	}); err != nil {
		log.Printf("export: write json: %v", err)
	}
}

// csvText neutralises values that a spreadsheet would treat as a formula. It
// only applies to text columns; numeric columns must stay numeric.
func csvText(value string) string {
	if value == "" {
		return value
	}
	switch value[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + value
	}
	return value
}

// exportTotal matches the count page, which shows 0 when nothing was sold.
// The SQL window sum is null when every line is untouched.
func exportTotal(value string) string {
	if value == "" {
		return "0"
	}
	return formatQuantity(value)
}

func optionalQuantity(value string) *string {
	if value == "" {
		return nil
	}
	formatted := formatQuantity(value)
	return &formatted
}

func optionalText(value sql.NullString) *string {
	if !value.Valid || value.String == "" {
		return nil
	}
	text := value.String
	return &text
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	text := value
	return &text
}

func optionalTime(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	t := value.Time
	return &t
}

func derefText(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func formatExportTime(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.Format(time.RFC3339)
}
