package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gaborgoczan/nacho/internal/auth"
	"github.com/gaborgoczan/nacho/internal/db"
)

const maxWaiterNamesLen = 200

var (
	errCountNotDraft = errors.New("stock count is no longer a draft")
)

type countsData struct {
	Title  string
	User   auth.Session
	Counts []db.ListStockCountsRow
	Notice string
}

type countNewData struct {
	Title        string
	User         auth.Session
	Error        string
	BusinessDate string
	WaiterNames  string
}

type countEntryProduct struct {
	ID           int64
	Name         string
	Unit         string
	Active       bool
	PricePerUnit string
	Opening      string
	Inbound      string
	Closing      string
	Negative     bool
}

type countDetailData struct {
	Title        string
	User         auth.Session
	Count        db.GetStockCountRow
	IsDraft      bool
	CanEdit      bool
	BusinessDate string
	WaiterNames  string
	Products     []countEntryProduct
	Lines        []db.ListStockCountLinesRow
	Total        string
	Warnings     bool
	NeedsConfirm bool
	Error        string
	Notice       string
}

type countHeader struct {
	BusinessDate time.Time
	WaiterNames  string
}

type countLineInput struct {
	ProductID int64
	Inbound   string
	Closing   string
}

func (a *app) countsPage(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("countsPage: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	counts, err := a.queries.ListStockCounts(r.Context(), db.ListStockCountsParams{
		SeeAllDrafts: canManageStockCounts(sess),
		ViewerID:     sess.UserID,
	})
	if err != nil {
		log.Printf("counts: list: %v", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	var notice string
	switch {
	case r.URL.Query().Get("saved") == "submitted":
		notice = "Count submitted."
	case r.URL.Query().Get("discarded") == "1":
		notice = "Draft discarded."
	}

	a.render(w, http.StatusOK, "counts", countsData{
		Title:  "Stock counts",
		User:   sess,
		Counts: counts,
		Notice: notice,
	})
}

func (a *app) countNewPage(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("countNewPage: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	id, err := a.queries.GetDraftStockCountByUser(r.Context(), sess.UserID)
	switch {
	case err == nil:
		http.Redirect(w, r, fmt.Sprintf("/counts/%d", id), http.StatusSeeOther)
		return
	case errors.Is(err, sql.ErrNoRows):
	default:
		log.Printf("counts: find draft: %v", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	a.render(w, http.StatusOK, "count_new", countNewData{
		Title:        "New count",
		User:         sess,
		BusinessDate: time.Now().Format("2006-01-02"),
	})
}

func (a *app) countCreate(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("countCreate: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	if id, err := a.queries.GetDraftStockCountByUser(r.Context(), sess.UserID); err == nil {
		http.Redirect(w, r, fmt.Sprintf("/counts/%d", id), http.StatusSeeOther)
		return
	} else if !errors.Is(err, sql.ErrNoRows) {
		log.Printf("counts: find draft: %v", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	data := countNewData{Title: "New count", User: sess}

	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		data.Error = "Could not read that form. Please try again."
		a.render(w, http.StatusBadRequest, "count_new", data)
		return
	}

	data.BusinessDate = strings.TrimSpace(r.PostFormValue("business_date"))
	data.WaiterNames = strings.TrimSpace(r.PostFormValue("waiter_names"))

	header, message := parseCountHeader(r)
	if message != "" {
		data.Error = message
		a.render(w, http.StatusBadRequest, "count_new", data)
		return
	}

	id, err := a.queries.CreateStockCount(r.Context(), db.CreateStockCountParams{
		BusinessDate: header.BusinessDate,
		WaiterNames:  header.WaiterNames,
		CreatedBy:    sess.UserID,
	})
	if err != nil {
		// The partial unique index enforces one draft per user; a second tab
		// can race with the check above.
		if isUniqueViolation(err) {
			if draftID, findErr := a.queries.GetDraftStockCountByUser(r.Context(), sess.UserID); findErr == nil {
				http.Redirect(w, r, fmt.Sprintf("/counts/%d", draftID), http.StatusSeeOther)
				return
			}
		}
		log.Printf("counts: create: %v", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, fmt.Sprintf("/counts/%d", id), http.StatusSeeOther)
}

func (a *app) countPage(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("countPage: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	count, ok := a.stockCountOr404(w, r)
	if !ok {
		return
	}

	if count.Status == "draft" && !canEditStockCount(sess, count.CreatedBy) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	data, err := a.loadCountDetail(r.Context(), count, sess)
	if err != nil {
		log.Printf("counts: load %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	switch r.URL.Query().Get("saved") {
	case "draft":
		data.Notice = "Draft saved."
	case "submitted":
		data.Notice = "Count submitted."
	}

	a.render(w, http.StatusOK, "count", data)
}

func (a *app) countSave(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("countSave: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	count, ok := a.stockCountOr404(w, r)
	if !ok {
		return
	}
	if count.Status != "draft" {
		http.Error(w, "This count has already been submitted.", http.StatusConflict)
		return
	}
	if !canEditStockCount(sess, count.CreatedBy) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := r.ParseForm(); err != nil {
		a.renderCountFormError(w, r, sess, count, "Could not read that form. Please try again.")
		return
	}

	action := r.PostFormValue("action")
	if action != "save" && action != "submit" {
		action = "save"
	}
	confirm := r.URL.Query().Get("confirm") == "1" || r.PostFormValue("confirm") == "1"

	header, message := parseCountHeader(r)
	if message != "" {
		a.renderCountFormError(w, r, sess, count, message)
		return
	}

	products, err := a.queries.ListStockCountEntryProducts(r.Context(), count.ID)
	if err != nil {
		log.Printf("counts: entry products %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	lines, message := parseCountLines(r.PostForm, products)
	if message != "" {
		a.renderCountFormError(w, r, sess, count, message)
		return
	}
	if action == "submit" && len(lines) == 0 {
		a.renderCountFormError(w, r, sess, count, "Enter closing stock for at least one product before submitting.")
		return
	}

	var (
		needsConfirm bool
		submitted    bool
	)

	err = a.withTx(r.Context(), func(q *db.Queries) error {
		status, err := q.LockStockCount(r.Context(), count.ID)
		if err != nil {
			return err
		}
		if status != "draft" {
			return errCountNotDraft
		}

		if err := saveCountDraft(r.Context(), q, count.ID, header, lines); err != nil {
			return err
		}
		if action != "submit" {
			return nil
		}

		derived, err := q.ListStockCountLines(r.Context(), count.ID)
		if err != nil {
			return err
		}
		if !confirm && anyNegative(derived) {
			// Keep the newly saved draft, then ask before submitting.
			needsConfirm = true
			return nil
		}

		if err := q.SnapshotStockCountPrices(r.Context(), count.ID); err != nil {
			return err
		}
		rows, err := q.SubmitStockCount(r.Context(), db.SubmitStockCountParams{
			SubmittedBy: sql.NullInt64{Int64: sess.UserID, Valid: true},
			ID:          count.ID,
		})
		if err != nil {
			return err
		}
		if rows != 1 {
			return errCountNotDraft
		}
		submitted = true
		return nil
	})
	if err != nil {
		if errors.Is(err, errCountNotDraft) {
			http.Error(w, "This count has already been submitted.", http.StatusConflict)
			return
		}
		log.Printf("counts: save %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	if submitted {
		http.Redirect(w, r, fmt.Sprintf("/counts/%d?saved=submitted", count.ID), http.StatusSeeOther)
		return
	}

	if needsConfirm {
		updated, err := a.queries.GetStockCount(r.Context(), count.ID)
		if err != nil {
			log.Printf("counts: reload %d: %v", count.ID, err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		data, err := a.loadCountDetail(r.Context(), updated, sess)
		if err != nil {
			log.Printf("counts: load after save %d: %v", count.ID, err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		data.NeedsConfirm = true
		a.render(w, http.StatusOK, "count", data)
		return
	}

	http.Redirect(w, r, fmt.Sprintf("/counts/%d?saved=draft", count.ID), http.StatusSeeOther)
}

func (a *app) countDiscard(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("countDiscard: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	count, ok := a.stockCountOr404(w, r)
	if !ok {
		return
	}
	if count.Status != "draft" {
		http.Error(w, "Submitted counts cannot be discarded.", http.StatusConflict)
		return
	}
	if !canEditStockCount(sess, count.CreatedBy) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	rows, err := a.queries.DeleteStockCountDraft(r.Context(), count.ID)
	if err != nil {
		log.Printf("counts: discard %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if rows == 0 {
		http.Error(w, "This count is no longer a draft.", http.StatusConflict)
		return
	}

	http.Redirect(w, r, "/counts?discarded=1", http.StatusSeeOther)
}

func (a *app) loadCountDetail(ctx context.Context, count db.GetStockCountRow, sess auth.Session) (countDetailData, error) {
	data := countDetailData{
		Title:        "Stock count",
		User:         sess,
		Count:        count,
		IsDraft:      count.Status == "draft",
		CanEdit:      count.Status == "draft" && canEditStockCount(sess, count.CreatedBy),
		BusinessDate: count.BusinessDate.Format("2006-01-02"),
		WaiterNames:  count.WaiterNames,
	}

	lines, err := a.queries.ListStockCountLines(ctx, count.ID)
	if err != nil {
		return data, err
	}
	data.Lines = lines
	data.Warnings = anyNegative(lines)
	data.Total, err = sumLineSums(lines)
	if err != nil {
		return data, err
	}

	if !data.IsDraft {
		return data, nil
	}

	products, err := a.queries.ListStockCountEntryProducts(ctx, count.ID)
	if err != nil {
		return data, err
	}

	byProduct := make(map[int64]db.ListStockCountLinesRow, len(lines))
	for _, line := range lines {
		byProduct[line.ProductID] = line
	}

	data.Products = make([]countEntryProduct, 0, len(products))
	for _, product := range products {
		row := countEntryProduct{
			ID:           product.ID,
			Name:         product.Name,
			Unit:         product.Unit,
			Active:       product.Active,
			PricePerUnit: product.PricePerUnit,
			Opening:      product.Opening,
		}
		if line, ok := byProduct[product.ID]; ok {
			row.Inbound = formatQuantity(line.Inbound)
			row.Closing = formatQuantity(line.Closing)
			row.Negative = line.Negative
		}
		data.Products = append(data.Products, row)
	}

	return data, nil
}

func (a *app) renderCountFormError(w http.ResponseWriter, r *http.Request, sess auth.Session, count db.GetStockCountRow, message string) {
	data, err := a.loadCountDetail(r.Context(), count, sess)
	if err != nil {
		log.Printf("counts: load for error %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	data.Error = message
	if value := strings.TrimSpace(r.PostFormValue("business_date")); value != "" {
		data.BusinessDate = value
	}
	if value := strings.TrimSpace(r.PostFormValue("waiter_names")); value != "" {
		data.WaiterNames = value
	}
	for i := range data.Products {
		product := &data.Products[i]
		suffix := strconv.FormatInt(product.ID, 10)
		if value, ok := r.PostForm["inbound_"+suffix]; ok && len(value) > 0 {
			product.Inbound = strings.TrimSpace(value[0])
		}
		if value, ok := r.PostForm["closing_"+suffix]; ok && len(value) > 0 {
			product.Closing = strings.TrimSpace(value[0])
		}
	}

	a.render(w, http.StatusBadRequest, "count", data)
}

func (a *app) stockCountOr404(w http.ResponseWriter, r *http.Request) (db.GetStockCountRow, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return db.GetStockCountRow{}, false
	}

	count, err := a.queries.GetStockCount(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return db.GetStockCountRow{}, false
	}
	if err != nil {
		log.Printf("counts: get %d: %v", id, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return db.GetStockCountRow{}, false
	}

	return count, true
}

func (a *app) withTx(ctx context.Context, fn func(*db.Queries) error) error {
	if a.sqlDB == nil {
		return errors.New("app has no database handle")
	}

	tx, err := a.sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := fn(db.New(tx)); err != nil {
		return err
	}

	return tx.Commit()
}

func saveCountDraft(ctx context.Context, q *db.Queries, countID int64, header countHeader, lines []countLineInput) error {
	if err := q.UpdateStockCountDraft(ctx, db.UpdateStockCountDraftParams{
		BusinessDate: header.BusinessDate,
		WaiterNames:  header.WaiterNames,
		ID:           countID,
	}); err != nil {
		return err
	}

	if err := q.DeleteStockCountLines(ctx, countID); err != nil {
		return err
	}

	for _, line := range lines {
		if err := q.InsertStockCountLine(ctx, db.InsertStockCountLineParams{
			CountID:   countID,
			ProductID: line.ProductID,
			Inbound:   line.Inbound,
			Closing:   line.Closing,
		}); err != nil {
			return err
		}
	}

	return nil
}

func parseCountHeader(r *http.Request) (countHeader, string) {
	dateRaw := strings.TrimSpace(r.PostFormValue("business_date"))
	names := strings.TrimSpace(r.PostFormValue("waiter_names"))

	if dateRaw == "" {
		return countHeader{}, "Enter a business date."
	}
	date, err := time.Parse("2006-01-02", dateRaw)
	if err != nil {
		return countHeader{}, "Enter a valid business date."
	}
	if names == "" {
		return countHeader{}, "Enter the waiters who worked this period."
	}
	if utf8.RuneCountInString(names) > maxWaiterNamesLen {
		return countHeader{}, "Waiter names are too long (200 characters maximum)."
	}

	return countHeader{BusinessDate: date, WaiterNames: names}, ""
}

func parseCountLines(values url.Values, products []db.ListStockCountEntryProductsRow) ([]countLineInput, string) {
	lines := make([]countLineInput, 0, len(products))

	for _, product := range products {
		suffix := strconv.FormatInt(product.ID, 10)
		inbound := strings.TrimSpace(values.Get("inbound_" + suffix))
		closing := strings.TrimSpace(values.Get("closing_" + suffix))

		if inbound == "" && closing == "" {
			continue
		}
		if closing == "" {
			return nil, fmt.Sprintf("Enter closing stock for %s, or leave both fields blank to skip it.", product.Name)
		}
		if inbound == "" {
			inbound = "0"
		}
		if message := quantityError(inbound, product.Unit, "Inbound", product.Name); message != "" {
			return nil, message
		}
		if message := quantityError(closing, product.Unit, "Closing", product.Name); message != "" {
			return nil, message
		}

		lines = append(lines, countLineInput{
			ProductID: product.ID,
			Inbound:   inbound,
			Closing:   closing,
		})
	}

	return lines, ""
}

func quantityError(value, unit, label, product string) string {
	if unit == productUnitPiece {
		if !productPieceStockPattern.MatchString(value) {
			return fmt.Sprintf("%s for %s must be a whole number.", label, product)
		}
		return ""
	}
	if !productLiterStockPattern.MatchString(value) {
		return fmt.Sprintf("%s for %s must be a number with up to 3 decimals.", label, product)
	}
	return ""
}

func canManageStockCounts(sess auth.Session) bool {
	return sess.Role == auth.RoleAdmin || sess.Role == auth.RoleManager
}

func canEditStockCount(sess auth.Session, createdBy int64) bool {
	return sess.UserID == createdBy || canManageStockCounts(sess)
}

func anyNegative(lines []db.ListStockCountLinesRow) bool {
	for _, line := range lines {
		if line.Negative {
			return true
		}
	}
	return false
}

func sumLineSums(lines []db.ListStockCountLinesRow) (string, error) {
	total := new(big.Rat)
	for _, line := range lines {
		value, ok := new(big.Rat).SetString(line.LineSum)
		if !ok {
			return "", fmt.Errorf("invalid line sum %q", line.LineSum)
		}
		total.Add(total, value)
	}
	return formatQuantity(total.FloatString(2)), nil
}

func formatDate(t time.Time) string {
	return t.Format("Mon 02 Jan 2006")
}

func formatDateTime(t time.Time) string {
	return t.Format("02 Jan 2006 15:04")
}
