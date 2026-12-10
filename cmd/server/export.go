package main

import (
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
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
	Corrections     []exportCorrection `json:"corrections"`
	Lines           []exportLine       `json:"lines"`
}

func (a *app) countExportCSV(w http.ResponseWriter, r *http.Request) {
	a.exportCount(w, r, exportCSV)
}

func (a *app) countExportJSON(w http.ResponseWriter, r *http.Request) {
	a.exportCount(w, r, exportJSON)
}

// exportCount writes one submitted count. CSV is one row per product; JSON is
// the count object with its lines and full correction log.
func (a *app) exportCount(w http.ResponseWriter, r *http.Request, format string) {
	count, ok := a.stockCountOr404(w, r)
	if !ok {
		return
	}
	if count.Status != "submitted" {
		http.Error(w, "Only submitted counts can be exported.", http.StatusConflict)
		return
	}

	rows, err := a.queries.ListStockCountExportLines(r.Context(), count.ID)
	if err != nil {
		log.Printf("export: count %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	corrections, err := loadCountCorrections(r.Context(), a.queries, count.ID)
	if err != nil {
		log.Printf("export: corrections %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	document := buildExportCount(rows, count)
	document.Corrections = buildExportCorrections(corrections)

	writeExport(w, format, document, "stock-count-"+count.BusinessDate.Format(businessDateLayout))
}

// buildExportCount takes the count header from the count row and the measured
// lines from the export query, so the numbers match the count page exactly. A
// submitted count with no recorded lines stays exportable with an empty table.
func buildExportCount(rows []db.ListStockCountExportLinesRow, header db.GetStockCountRow) exportCount {
	count := exportCount{
		ID:           header.ID,
		BusinessDate: header.BusinessDate.Format(businessDateLayout),
		WaiterNames:  header.WaiterNames,
		EnteredBy:    header.CreatedByName,
		SubmittedBy:  optionalText(header.SubmittedByName),
		SubmittedAt:  optionalTime(header.SubmittedAt),
		Total:        "0",
		Lines:        make([]exportLine, 0, len(rows)),
	}

	for _, row := range rows {
		count.Total = exportTotal(row.CountTotal)
		count.CorrectionCount = row.CorrectionCount
		count.Lines = append(count.Lines, exportLine{
			ProductID:    row.ProductID,
			Product:      row.Name,
			Unit:         row.Unit,
			Opening:      formatQuantity(row.Opening),
			Inbound:      optionalQuantity(row.Inbound),
			Sold:         optionalQuantity(row.Sold),
			Closing:      optionalQuantity(row.Closing),
			PricePerUnit: formatQuantity(row.PricePerUnit),
			LineSum:      optionalQuantity(row.LineSum),
		})
	}

	return count
}

func buildExportCorrections(corrections []countCorrection) []exportCorrection {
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

func writeExport(w http.ResponseWriter, format string, count exportCount, filename string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename+"."+format))

	switch format {
	case exportCSV:
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		writeExportCSV(w, count)
	case exportJSON:
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		writeExportJSON(w, count)
	default:
		http.Error(w, "unsupported export format", http.StatusBadRequest)
	}
}

func writeExportCSV(w http.ResponseWriter, count exportCount) {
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

	writer.Flush()
	if err := writer.Error(); err != nil {
		log.Printf("export: flush csv: %v", err)
	}
}

func writeExportJSON(w http.ResponseWriter, count exportCount) {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(count); err != nil {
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
