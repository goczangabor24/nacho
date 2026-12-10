package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gaborgoczan/nacho/internal/auth"
	"github.com/gaborgoczan/nacho/internal/db"
)

const maxCorrectionReasonLen = 500

var (
	errCountNotSubmitted         = errors.New("stock count is not submitted")
	errNoCorrectionChanges       = errors.New("correction has no changes")
	errInvalidCorrectionPassword = errors.New("correction password is incorrect")
)

type countCorrectData struct {
	Title           string
	User            auth.Session
	Count           db.GetStockCountRow
	CanChangeHeader bool
	BusinessDate    string
	WaiterNames     string
	Reason          string
	Products        []countEntryProduct
	Warnings        bool
	Error           string
}

type correctionInput struct {
	Header      countHeader
	Lines       []countLineInput
	Reason      string
	CorrectedBy int64
	Now         time.Time
}

type correctionValue struct {
	Old string `json:"old"`
	New string `json:"new"`
}

type correctionLineChange struct {
	ProductID int64           `json:"product_id"`
	Name      string          `json:"name"`
	Inbound   correctionValue `json:"inbound"`
	Closing   correctionValue `json:"closing"`
}

type correctionHeaderChange struct {
	BusinessDate correctionValue `json:"business_date"`
	WaiterNames  correctionValue `json:"waiter_names"`
}

type correctionLog struct {
	Lines  []correctionLineChange  `json:"lines,omitempty"`
	Header *correctionHeaderChange `json:"header,omitempty"`
}

type countCorrection struct {
	CorrectedByName string
	CorrectedAt     time.Time
	Reason          string
	Log             correctionLog
}

// loadCountCorrections turns the append-only audit rows into something the
// count page can display. A malformed payload is an error rather than silently
// hidden history.
func loadCountCorrections(ctx context.Context, q *db.Queries, countID int64) ([]countCorrection, error) {
	rows, err := q.ListStockCountCorrections(ctx, countID)
	if err != nil {
		return nil, err
	}
	corrections := make([]countCorrection, 0, len(rows))
	for _, row := range rows {
		var log correctionLog
		if len(row.Changes) > 0 {
			if err := json.Unmarshal(row.Changes, &log); err != nil {
				return nil, fmt.Errorf("decode correction %d: %w", row.ID, err)
			}
		}
		corrections = append(corrections, countCorrection{
			CorrectedByName: row.CorrectedByName,
			CorrectedAt:     row.CorrectedAt,
			Reason:          row.Reason.String,
			Log:             log,
		})
	}
	return corrections, nil
}

type correctionDateError struct {
	message string
}

func (e correctionDateError) Error() string { return e.message }

func (a *app) countCorrectPage(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("countCorrectPage: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	count, ok := a.stockCountOr404(w, r)
	if !ok {
		return
	}
	if count.Status != "submitted" {
		http.Error(w, "Only submitted counts can be corrected.", http.StatusConflict)
		return
	}

	data, err := a.loadCorrectionDetail(r.Context(), count, sess)
	if err != nil {
		log.Printf("corrections: load %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	a.render(w, http.StatusOK, "count_correct", data)
}

func (a *app) countCorrectSubmit(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("countCorrectSubmit: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	count, ok := a.stockCountOr404(w, r)
	if !ok {
		return
	}
	if count.Status != "submitted" {
		http.Error(w, "Only submitted counts can be corrected.", http.StatusConflict)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := r.ParseForm(); err != nil {
		a.renderCorrectionError(w, r, count, sess, "Could not read that form. Please try again.", nil)
		return
	}

	throttleKey := "correct:" + strconv.FormatInt(sess.UserID, 10)
	if !a.throttle.Allow(throttleKey) {
		a.renderCorrectionError(w, r, count, sess, "Too many incorrect password attempts. Try again in a few minutes.", nil)
		return
	}

	if err := verifyCorrectionPassword(r.Context(), a.queries, sess.UserID, r.PostFormValue("password")); err != nil {
		if errors.Is(err, errInvalidCorrectionPassword) {
			a.throttle.Fail(throttleKey)
			a.renderCorrectionError(w, r, count, sess, "Incorrect password.", nil)
			return
		}
		log.Printf("corrections: verify password for %d: %v", sess.UserID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	header := countHeader{BusinessDate: count.BusinessDate, WaiterNames: count.WaiterNames}
	if canManageStockCounts(sess) {
		posted, message := parseCountHeader(r)
		if message != "" {
			a.renderCorrectionError(w, r, count, sess, message, nil)
			return
		}
		header = posted
	}

	reason := strings.TrimSpace(r.PostFormValue("reason"))
	if utf8.RuneCountInString(reason) > maxCorrectionReasonLen {
		a.renderCorrectionError(w, r, count, sess, "Reason is too long (500 characters maximum).", nil)
		return
	}

	lines, err := a.queries.ListStockCountLines(r.Context(), count.ID)
	if err != nil {
		log.Printf("corrections: lines %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	parsed, problems := parseCountLines(r.PostForm, correctionEntryProducts(lines))
	if len(problems) > 0 {
		a.renderCorrectionError(w, r, count, sess, "", problems)
		return
	}

	err = a.withTx(r.Context(), func(q *db.Queries) error {
		return applyCountCorrection(r.Context(), q, count.ID, correctionInput{
			Header:      header,
			Lines:       parsed,
			Reason:      reason,
			CorrectedBy: sess.UserID,
			Now:         time.Now(),
		})
	})
	if err != nil {
		var dateProblem correctionDateError
		switch {
		case errors.Is(err, errNoCorrectionChanges):
			http.Redirect(w, r, fmt.Sprintf("/counts/%d?corrected=none", count.ID), http.StatusSeeOther)
			return
		case errors.As(err, &dateProblem):
			a.renderCorrectionError(w, r, count, sess, dateProblem.message, nil)
			return
		case errors.Is(err, errCountNotSubmitted):
			http.Error(w, "Only submitted counts can be corrected.", http.StatusConflict)
			return
		default:
			log.Printf("corrections: apply %d: %v", count.ID, err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
	}

	a.throttle.Success(throttleKey)
	http.Redirect(w, r, fmt.Sprintf("/counts/%d?corrected=1", count.ID), http.StatusSeeOther)
}

func (a *app) loadCorrectionDetail(ctx context.Context, count db.GetStockCountRow, sess auth.Session) (countCorrectData, error) {
	data := countCorrectData{
		Title:           "Correct stock count",
		User:            sess,
		Count:           count,
		CanChangeHeader: canManageStockCounts(sess),
		BusinessDate:    count.BusinessDate.Format(businessDateLayout),
		WaiterNames:     count.WaiterNames,
	}

	lines, err := a.queries.ListStockCountLines(ctx, count.ID)
	if err != nil {
		return data, err
	}
	data.Warnings = anyNegative(lines)
	data.Products = correctionProducts(lines)
	return data, nil
}

// correctionProducts pre-fills the correction form from the submitted lines.
// Inbound and closing stay blank when they were never counted, exactly like the
// draft form.
func correctionProducts(lines []db.ListStockCountLinesRow) []countEntryProduct {
	products := make([]countEntryProduct, 0, len(lines))
	for _, line := range lines {
		products = append(products, countEntryProduct{
			ID:           line.ProductID,
			Name:         line.Name,
			Unit:         line.Unit,
			Active:       true,
			PricePerUnit: line.PricePerUnit,
			Opening:      line.Opening,
			Inbound:      formatQuantity(line.Inbound),
			Sold:         formatQuantity(line.Sold),
			Closing:      formatQuantity(line.Closing),
			Negative:     line.Negative,
		})
	}
	return products
}

func (a *app) renderCorrectionError(w http.ResponseWriter, r *http.Request, count db.GetStockCountRow, sess auth.Session, message string, problems []countLineProblem) {
	data, err := a.loadCorrectionDetail(r.Context(), count, sess)
	if err != nil {
		log.Printf("corrections: load for error %d: %v", count.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	if message == "" && len(problems) > 0 {
		message = "Fix the highlighted lines before saving the correction."
	}
	data.Error = message
	data.Reason = strings.TrimSpace(r.PostFormValue("reason"))

	if data.CanChangeHeader {
		if value := strings.TrimSpace(r.PostFormValue("business_date")); value != "" {
			data.BusinessDate = value
		}
		if value := strings.TrimSpace(r.PostFormValue("waiter_names")); value != "" {
			data.WaiterNames = value
		}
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

	a.render(w, http.StatusBadRequest, "count_correct", data)
}

// correctionEntryProducts adapts the submitted roster for the same quantity
// parser the draft form uses, so sold/closing solving stays identical.
func correctionEntryProducts(lines []db.ListStockCountLinesRow) []db.ListStockCountEntryProductsRow {
	products := make([]db.ListStockCountEntryProductsRow, 0, len(lines))
	for _, line := range lines {
		products = append(products, db.ListStockCountEntryProductsRow{
			ID:           line.ProductID,
			Name:         line.Name,
			Unit:         line.Unit,
			Active:       true,
			PricePerUnit: line.PricePerUnit,
			Opening:      line.Opening,
		})
	}
	return products
}

func verifyCorrectionPassword(ctx context.Context, q *db.Queries, userID int64, password string) error {
	if password == "" {
		return errInvalidCorrectionPassword
	}
	user, err := q.GetUserByID(ctx, userID)
	if err != nil {
		return err
	}
	if err := auth.ComparePassword(user.PasswordHash, password); err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			return errInvalidCorrectionPassword
		}
		return err
	}
	return nil
}

// applyCountCorrection runs inside a transaction. It locks the count chain so a
// correction cannot race a submission, validates a date move against the
// neighbouring counts, updates quantities in place (price snapshots stay), and
// appends the audit row.
func applyCountCorrection(ctx context.Context, q *db.Queries, countID int64, in correctionInput) error {
	if _, err := q.LockStockCountChain(ctx); err != nil {
		return err
	}
	status, err := q.LockStockCount(ctx, countID)
	if err != nil {
		return err
	}
	if status != "submitted" {
		return errCountNotSubmitted
	}

	current, err := q.GetStockCount(ctx, countID)
	if err != nil {
		return err
	}

	currentLines, err := q.ListStockCountLines(ctx, countID)
	if err != nil {
		return err
	}

	headerChange := correctionHeaderChanges(
		countHeader{BusinessDate: current.BusinessDate, WaiterNames: current.WaiterNames},
		in.Header,
	)
	if headerChange != nil && !sameDate(current.BusinessDate, in.Header.BusinessDate) {
		window, err := q.GetCorrectionNeighbourDates(ctx, db.GetCorrectionNeighbourDatesParams{
			BusinessDate: in.Header.BusinessDate,
			CountID:      countID,
		})
		if err != nil {
			return err
		}
		if err := validateCorrectionDate(in.Header.BusinessDate, window, in.Now); err != nil {
			return err
		}
	}

	inputs := make(map[int64]countLineInput, len(in.Lines))
	for _, line := range in.Lines {
		inputs[line.ProductID] = line
	}

	lineChanges, changed := correctionLineChanges(currentLines, inputs)
	if headerChange == nil && !changed {
		return errNoCorrectionChanges
	}

	for _, change := range lineChanges {
		input := inputs[change.ProductID]
		if err := q.UpdateStockCountLineQuantities(ctx, db.UpdateStockCountLineQuantitiesParams{
			Inbound:   nullableQuantity(input.Inbound),
			Closing:   nullableQuantity(input.Closing),
			CountID:   countID,
			ProductID: change.ProductID,
		}); err != nil {
			return err
		}
	}

	if headerChange != nil {
		if err := q.UpdateSubmittedStockCountHeader(ctx, db.UpdateSubmittedStockCountHeaderParams{
			BusinessDate: in.Header.BusinessDate,
			WaiterNames:  in.Header.WaiterNames,
			ID:           countID,
		}); err != nil {
			return err
		}
	}

	payload, err := json.Marshal(correctionLog{Lines: lineChanges, Header: headerChange})
	if err != nil {
		return err
	}

	_, err = q.InsertStockCountCorrection(ctx, db.InsertStockCountCorrectionParams{
		CountID:     countID,
		CorrectedBy: in.CorrectedBy,
		Reason:      nullableText(in.Reason),
		Changes:     payload,
	})
	return err
}

// correctionLineChanges compares stored quantities with the submitted inputs.
// A product missing from inputs was cleared back to "not counted".
func correctionLineChanges(current []db.ListStockCountLinesRow, inputs map[int64]countLineInput) ([]correctionLineChange, bool) {
	var changes []correctionLineChange
	for _, line := range current {
		input, ok := inputs[line.ProductID]
		newInbound, newClosing := "", ""
		if ok {
			newInbound, newClosing = input.Inbound, input.Closing
		}
		if sameQuantity(line.Inbound, newInbound) && sameQuantity(line.Closing, newClosing) {
			continue
		}
		changes = append(changes, correctionLineChange{
			ProductID: line.ProductID,
			Name:      line.Name,
			Inbound:   correctionValue{Old: formatQuantity(line.Inbound), New: formatQuantity(newInbound)},
			Closing:   correctionValue{Old: formatQuantity(line.Closing), New: formatQuantity(newClosing)},
		})
	}
	return changes, len(changes) > 0
}

func correctionHeaderChanges(old, new countHeader) *correctionHeaderChange {
	dateChanged := !sameDate(old.BusinessDate, new.BusinessDate)
	namesChanged := old.WaiterNames != new.WaiterNames
	if !dateChanged && !namesChanged {
		return nil
	}
	return &correctionHeaderChange{
		BusinessDate: correctionValue{
			Old: old.BusinessDate.Format(businessDateLayout),
			New: new.BusinessDate.Format(businessDateLayout),
		},
		WaiterNames: correctionValue{Old: old.WaiterNames, New: new.WaiterNames},
	}
}

func validateCorrectionDate(date time.Time, window db.GetCorrectionNeighbourDatesRow, now time.Time) error {
	tomorrow := now.AddDate(0, 0, 1)
	if date.Format(businessDateLayout) > tomorrow.Format(businessDateLayout) {
		return correctionDateError{message: fmt.Sprintf(
			"Business date cannot be later than tomorrow (%s).", formatDate(tomorrow),
		)}
	}
	if window.HasPrevious && date.Format(businessDateLayout) <= window.PreviousDate.Format(businessDateLayout) {
		if sameDate(date, window.PreviousDate) {
			return correctionDateError{message: fmt.Sprintf(
				"Another count is already dated %s. Choose a different date.", formatDate(date),
			)}
		}
		return correctionDateError{message: fmt.Sprintf(
			"A count dated %s already comes before it. Choose a date after that.", formatDate(window.PreviousDate),
		)}
	}
	if window.HasNext && date.Format(businessDateLayout) >= window.NextDate.Format(businessDateLayout) {
		if sameDate(date, window.NextDate) {
			return correctionDateError{message: fmt.Sprintf(
				"Another count is already dated %s. Choose a different date.", formatDate(date),
			)}
		}
		return correctionDateError{message: fmt.Sprintf(
			"A count dated %s already comes after it. Choose a date before that.", formatDate(window.NextDate),
		)}
	}
	return nil
}

func sameDate(a, b time.Time) bool {
	return a.Format(businessDateLayout) == b.Format(businessDateLayout)
}

func nullableQuantity(value string) sql.NullString {
	if value == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: value, Valid: true}
}

func nullableText(value string) sql.NullString {
	if value == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: value, Valid: true}
}
