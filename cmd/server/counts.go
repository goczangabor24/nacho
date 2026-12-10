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
	Title     string
	User      auth.Session
	Counts    []db.ListStockCountsRow
	Notice    string
	CanExport bool
}

type countNewData struct {
	Title        string
	User         auth.Session
	Error        string
	BusinessDate string
	WaiterNames  string
}

type countEntryProduct struct {
	ID               int64
	Name             string
	Unit             string
	Active           bool
	PricePerUnit     string
	Opening          string
	Inbound          string
	Sold             string
	Closing          string
	Negative         bool
	LineError        string
	SuggestedClosing string
	SuggestedSold    string
}

type countDetailData struct {
	Title         string
	User          auth.Session
	Count         db.GetStockCountRow
	IsDraft       bool
	CanEdit       bool
	CanExport     bool
	BusinessDate  string
	WaiterNames   string
	LastSubmitted string
	Products      []countEntryProduct
	Lines         []db.ListStockCountLinesRow
	Corrections   []countCorrection
	Total         string
	Warnings      bool
	NeedsConfirm  bool
	Error         string
	Notice        string
}

type countHeader struct {
	BusinessDate time.Time
	WaiterNames  string
}

type countLineInput struct {
	ProductID int64
	Inbound   string
	Sold      string
	Closing   string
}

type countLineProblem struct {
	ProductID        int64
	Message          string
	SuggestedClosing string
	SuggestedSold    string
}

// maxStockQuantity is the largest value numeric(12, 3) can hold.
var maxStockQuantity = big.NewRat(999_999_999_999, 1000)

const businessDateLayout = "2006-01-02"

const (
	countDateBeforeLast = "before-last"
	countDateInFuture   = "future"
)

// countDateProblem is returned when a submitted business date would break the
// single ordered chain of counts.
type countDateProblem struct {
	kind string
	date time.Time
}

func (e countDateProblem) Error() string {
	if e.kind == countDateInFuture {
		return "business date is later than tomorrow"
	}
	return "business date is not later than the last submitted count"
}

func countDateMessage(problem countDateProblem) string {
	if problem.kind == countDateInFuture {
		return fmt.Sprintf("Business date cannot be later than tomorrow (%s).", formatDate(problem.date))
	}
	return fmt.Sprintf(
		"The most recent submitted count is dated %s. Enter a later business date.",
		formatDate(problem.date),
	)
}

// validateCountBusinessDate keeps the submitted chain strictly ordered. Dates
// compare as civil dates, so the server's timezone does not shift midnight
// boundaries between the form value and the database value.
func validateCountBusinessDate(date, latest time.Time, hasLatest bool, now time.Time) error {
	tomorrow := now.AddDate(0, 0, 1)
	if date.Format(businessDateLayout) > tomorrow.Format(businessDateLayout) {
		return countDateProblem{kind: countDateInFuture, date: tomorrow}
	}
	if hasLatest && date.Format(businessDateLayout) <= latest.Format(businessDateLayout) {
		return countDateProblem{kind: countDateBeforeLast, date: latest}
	}
	return nil
}

// enforceCountBusinessDate serializes concurrent submissions, then applies the
// date rules. Called inside the submission transaction.
func enforceCountBusinessDate(ctx context.Context, q *db.Queries, date, now time.Time) error {
	if _, err := q.LockStockCountChain(ctx); err != nil {
		return err
	}
	latest, err := q.GetLatestSubmittedStockCountDate(ctx)
	if err != nil {
		return err
	}
	return validateCountBusinessDate(date, latest.LatestBusinessDate, latest.HasSubmitted, now)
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
		Title:     "Stock counts",
		User:      sess,
		Counts:    counts,
		Notice:    notice,
		CanExport: canManageStockCounts(sess),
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

	switch r.URL.Query().Get("corrected") {
	case "1":
		data.Notice = "Count corrected. Later counts use the updated stock."
	case "none":
		data.Notice = "No changes were made."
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
		a.renderCountFormError(w, r, sess, count, "Could not read that form. Please try again.", nil)
		return
	}

	action := r.PostFormValue("action")
	if action != "save" && action != "submit" {
		action = "save"
	}
	confirm := r.URL.Query().Get("confirm") == "1" || r.PostFormValue("confirm") == "1"

	header, message := parseCountHeader(r)
	if message != "" {
		a.renderCountFormError(w, r, sess, count, message, nil)
		return
	}

	products, err := a.queries.ListStockCountEntryProducts(r.Context(), count.ID)
	if err != nil {
		log.Printf("counts: entry products %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	lines, problems := parseCountLines(r.PostForm, products)
	if len(problems) > 0 {
		a.renderCountFormError(w, r, sess, count, "", problems)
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

		if action == "submit" {
			if err := enforceCountBusinessDate(r.Context(), q, header.BusinessDate, time.Now()); err != nil {
				return err
			}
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

		if err := snapshotCountRoster(r.Context(), q, count.ID, products, lines); err != nil {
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
		var dateProblem countDateProblem
		if errors.As(err, &dateProblem) {
			a.renderCountFormError(w, r, sess, count, countDateMessage(dateProblem), nil)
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
		CanExport:    count.Status != "draft" && canManageStockCounts(sess),
		BusinessDate: count.BusinessDate.Format(businessDateLayout),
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

	data.Corrections, err = loadCountCorrections(ctx, a.queries, count.ID)
	if err != nil {
		return data, err
	}

	if !data.IsDraft {
		return data, nil
	}

	latest, err := a.queries.GetLatestSubmittedStockCountDate(ctx)
	if err != nil {
		return data, err
	}
	if latest.HasSubmitted {
		data.LastSubmitted = formatDate(latest.LatestBusinessDate)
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
			row.Sold = formatQuantity(line.Sold)
			row.Closing = formatQuantity(line.Closing)
			row.Negative = line.Negative
		}
		data.Products = append(data.Products, row)
	}

	return data, nil
}

func (a *app) renderCountFormError(w http.ResponseWriter, r *http.Request, sess auth.Session, count db.GetStockCountRow, message string, problems []countLineProblem) {
	data, err := a.loadCountDetail(r.Context(), count, sess)
	if err != nil {
		log.Printf("counts: load for error %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	if message == "" && len(problems) > 0 {
		message = "Fix the highlighted lines before saving or submitting."
	}
	data.Error = message
	if value := strings.TrimSpace(r.PostFormValue("business_date")); value != "" {
		data.BusinessDate = value
	}
	if value := strings.TrimSpace(r.PostFormValue("waiter_names")); value != "" {
		data.WaiterNames = value
	}

	byProduct := make(map[int64]countLineProblem, len(problems))
	for _, problem := range problems {
		byProduct[problem.ProductID] = problem
	}

	for i := range data.Products {
		product := &data.Products[i]
		suffix := strconv.FormatInt(product.ID, 10)
		if value, ok := r.PostForm["inbound_"+suffix]; ok && len(value) > 0 {
			product.Inbound = strings.TrimSpace(value[0])
		}
		if value, ok := r.PostForm["sold_"+suffix]; ok && len(value) > 0 {
			product.Sold = strings.TrimSpace(value[0])
		}
		if value, ok := r.PostForm["closing_"+suffix]; ok && len(value) > 0 {
			product.Closing = strings.TrimSpace(value[0])
		}
		if problem, ok := byProduct[product.ID]; ok {
			product.LineError = problem.Message
			product.SuggestedClosing = problem.SuggestedClosing
			product.SuggestedSold = problem.SuggestedSold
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

// Measured lines were already saved with the draft. Complete the roster only
// on final submission, using the same eligible products as form validation.
func snapshotCountRoster(ctx context.Context, q *db.Queries, countID int64, products []db.ListStockCountEntryProductsRow, lines []countLineInput) error {
	measured := make(map[int64]bool, len(lines))
	for _, line := range lines {
		measured[line.ProductID] = true
	}
	for _, p := range products {
		if !measured[p.ID] {
			if err := q.InsertUntouchedStockCountLine(ctx, db.InsertUntouchedStockCountLineParams{CountID: countID, ProductID: p.ID}); err != nil {
				return err
			}
		}
	}
	return q.SnapshotStockCountPrices(ctx, countID)
}

func parseCountHeader(r *http.Request) (countHeader, string) {
	dateRaw := strings.TrimSpace(r.PostFormValue("business_date"))
	names := strings.TrimSpace(r.PostFormValue("waiter_names"))

	if dateRaw == "" {
		return countHeader{}, "Enter a business date."
	}
	date, err := time.Parse(businessDateLayout, dateRaw)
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

func parseCountLines(values url.Values, products []db.ListStockCountEntryProductsRow) ([]countLineInput, []countLineProblem) {
	lines := make([]countLineInput, 0, len(products))
	var problems []countLineProblem

	for _, product := range products {
		suffix := strconv.FormatInt(product.ID, 10)
		inboundRaw := normalizeQuantity(values.Get("inbound_" + suffix))
		soldRaw := normalizeQuantity(values.Get("sold_" + suffix))
		closingRaw := normalizeQuantity(values.Get("closing_" + suffix))

		if inboundRaw == "" && soldRaw == "" && closingRaw == "" {
			continue
		}

		fail := func(message string) {
			problems = append(problems, countLineProblem{ProductID: product.ID, Message: message})
		}

		opening, ok := new(big.Rat).SetString(product.Opening)
		if !ok {
			fail(fmt.Sprintf("Opening stock for %s is invalid.", product.Name))
			continue
		}

		inbound := new(big.Rat)
		if inboundRaw != "" {
			parsed, message := parseQuantity(inboundRaw, product.Unit, "Inbound", product.Name, false)
			if message != "" {
				fail(message)
				continue
			}
			inbound = parsed
		}

		var sold, closing *big.Rat
		if soldRaw != "" {
			parsed, message := parseQuantity(soldRaw, product.Unit, "Sold", product.Name, true)
			if message != "" {
				fail(message)
				continue
			}
			sold = parsed
		}
		if closingRaw != "" {
			parsed, message := parseQuantity(closingRaw, product.Unit, "Closing", product.Name, false)
			if message != "" {
				fail(message)
				continue
			}
			closing = parsed
		}

		switch {
		case sold == nil && closing == nil:
			// Only inbound was entered: stock arrived but nothing was sold.
			sold = new(big.Rat)
			closing = new(big.Rat).Add(opening, inbound)
		case sold == nil:
			// Closing was entered; calculate the implied sales.
			sold = new(big.Rat).Sub(new(big.Rat).Add(opening, inbound), closing)
		case closing == nil:
			// Sold was entered; calculate the implied closing stock.
			closing = new(big.Rat).Sub(new(big.Rat).Add(opening, inbound), sold)
		default:
			expectedClosing := new(big.Rat).Sub(new(big.Rat).Add(opening, inbound), sold)
			if expectedClosing.Cmp(closing) != 0 {
				soldFromClosing := new(big.Rat).Sub(new(big.Rat).Add(opening, inbound), closing)
				problems = append(problems, countLineProblem{
					ProductID: product.ID,
					Message: fmt.Sprintf(
						"%s: %s + %s - %s = %s, but closing is %s.",
						product.Name,
						formatRat(opening),
						formatRat(inbound),
						formatRat(sold),
						formatRat(expectedClosing),
						formatRat(closing),
					),
					SuggestedClosing: formatRat(expectedClosing),
					SuggestedSold:    formatRat(soldFromClosing),
				})
				continue
			}
		}

		if closing.Sign() < 0 {
			fail(fmt.Sprintf(
				"Sold for %s is more than opening plus inbound, so closing would be negative. Enter a smaller sold value or enter closing.",
				product.Name,
			))
			continue
		}
		if closing.Cmp(maxStockQuantity) > 0 {
			fail(fmt.Sprintf("Closing stock for %s is too large.", product.Name))
			continue
		}

		lines = append(lines, countLineInput{
			ProductID: product.ID,
			Inbound:   formatRat(inbound),
			Sold:      formatRat(sold),
			Closing:   formatRat(closing),
		})
	}

	return lines, problems
}

func parseQuantity(value, unit, label, product string, allowNegative bool) (*big.Rat, string) {
	if message := quantityError(value, unit, label, product, allowNegative); message != "" {
		return nil, message
	}
	number, ok := new(big.Rat).SetString(value)
	if !ok {
		return nil, fmt.Sprintf("%s for %s is not a valid number.", label, product)
	}
	return number, ""
}

func quantityError(value, unit, label, product string, allowNegative bool) string {
	if allowNegative {
		value = strings.TrimPrefix(value, "-")
	}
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

func formatRat(value *big.Rat) string {
	return formatQuantity(value.FloatString(3))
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
		if line.LineSum == "" {
			continue // Untouched product: no sale was recorded.
		}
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
