package main

import (
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gaborgoczan/nacho/internal/auth"
	"github.com/gaborgoczan/nacho/internal/db"
)

func TestValidateCountBusinessDate(t *testing.T) {
	now := time.Date(2026, 12, 10, 14, 30, 0, 0, time.UTC)
	last := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	date := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	}

	tests := []struct {
		name      string
		date      time.Time
		hasLast   bool
		wantError string
	}{
		{name: "first count today", date: date(2026, 12, 10)},
		{name: "first count tomorrow", date: date(2026, 12, 11)},
		{name: "first count day after tomorrow", date: date(2026, 12, 12), wantError: countDateInFuture},
		{name: "later than last", date: date(2026, 12, 8), hasLast: true},
		{name: "same as last is a duplicate", date: date(2026, 12, 7), hasLast: true, wantError: countDateBeforeLast},
		{name: "earlier than last", date: date(2026, 12, 6), hasLast: true, wantError: countDateBeforeLast},
		{name: "future wins over older chain", date: date(2026, 12, 20), hasLast: true, wantError: countDateInFuture},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCountBusinessDate(tc.date, last, tc.hasLast, now)
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			var problem countDateProblem
			if !errors.As(err, &problem) {
				t.Fatalf("want countDateProblem, got %v", err)
			}
			if problem.kind != tc.wantError {
				t.Fatalf("want kind %q, got %q", tc.wantError, problem.kind)
			}
		})
	}
}

func TestCountDateMessage(t *testing.T) {
	last := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	if got := countDateMessage(countDateProblem{kind: countDateBeforeLast, date: last}); !strings.Contains(got, "Mon 07 Dec 2026") {
		t.Fatalf("last-date message missing the date: %q", got)
	}
	if got := countDateMessage(countDateProblem{kind: countDateInFuture, date: last}); !strings.Contains(got, "later than tomorrow") {
		t.Fatalf("future message is unclear: %q", got)
	}
}

func TestCanEditStockCount(t *testing.T) {
	creator := auth.Session{UserID: 7, Role: auth.RoleWaiter}
	if !canEditStockCount(creator, 7) {
		t.Fatal("a waiter must edit their own draft")
	}
	if canEditStockCount(creator, 8) {
		t.Fatal("a waiter must not edit another waiter's draft")
	}
	for _, role := range []string{auth.RoleAdmin, auth.RoleManager} {
		if !canEditStockCount(auth.Session{UserID: 1, Role: role}, 8) {
			t.Fatalf("%s must edit any draft", role)
		}
	}
}

func TestParseCountHeader(t *testing.T) {
	tests := []struct {
		name    string
		values  url.Values
		wantErr bool
	}{
		{
			name:   "valid",
			values: url.Values{"business_date": {"2026-12-07"}, "waiter_names": {"  Anna, Gabor  "}},
		},
		{
			name:    "missing date",
			values:  url.Values{"waiter_names": {"Anna"}},
			wantErr: true,
		},
		{
			name:    "invalid date",
			values:  url.Values{"business_date": {"07/12/2026"}, "waiter_names": {"Anna"}},
			wantErr: true,
		},
		{
			name:    "blank names",
			values:  url.Values{"business_date": {"2026-12-07"}, "waiter_names": {"   "}},
			wantErr: true,
		},
		{
			name:    "names too long",
			values:  url.Values{"business_date": {"2026-12-07"}, "waiter_names": {strings.Repeat("a", 201)}},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			header, message := parseCountHeader(productFormRequest(t, tc.values))
			if tc.wantErr {
				if message == "" {
					t.Fatalf("expected an error, got header %+v", header)
				}
				return
			}
			if message != "" {
				t.Fatalf("unexpected error: %s", message)
			}
			if header.WaiterNames != "Anna, Gabor" {
				t.Fatalf("names not trimmed: %q", header.WaiterNames)
			}
			if got := header.BusinessDate.Format("2006-01-02"); got != "2026-12-07" {
				t.Fatalf("date: want 2026-12-07, got %s", got)
			}
		})
	}
}

func TestParseCountLines(t *testing.T) {
	products := []db.ListStockCountEntryProductsRow{
		{ID: 1, Name: "Beer", Unit: productUnitPiece, Opening: "10.000"},
		{ID: 2, Name: "Wine", Unit: productUnitLiter, Opening: "2.500"},
	}

	tests := []struct {
		name             string
		values           url.Values
		wantLines        int
		wantInbound      string
		wantClosing      string
		wantProblems     int
		wantSuggestClose string
		wantSuggestSold  string
	}{
		{
			name:      "blank skips product",
			values:    url.Values{},
			wantLines: 0,
		},
		{
			name:        "inbound only assumes no sales",
			values:      url.Values{"inbound_1": {"5"}},
			wantLines:   1,
			wantInbound: "5",
			wantClosing: "15",
		},
		{
			name:        "closing only calculates sold",
			values:      url.Values{"closing_1": {"8"}},
			wantLines:   1,
			wantInbound: "0",
			wantClosing: "8",
		},
		{
			name:        "sold only calculates closing",
			values:      url.Values{"sold_1": {"3"}},
			wantLines:   1,
			wantInbound: "0",
			wantClosing: "7",
		},
		{
			name:        "comma inbound and sold",
			values:      url.Values{"inbound_2": {"0,5"}, "sold_2": {"1,25"}},
			wantLines:   1,
			wantInbound: "0.5",
			wantClosing: "1.75",
		},
		{
			name:        "comma closing",
			values:      url.Values{"closing_2": {"2,25"}},
			wantLines:   1,
			wantInbound: "0",
			wantClosing: "2.25",
		},
		{
			name:        "both present and matching",
			values:      url.Values{"inbound_1": {"2"}, "sold_1": {"3"}, "closing_1": {"9"}},
			wantLines:   1,
			wantInbound: "2",
			wantClosing: "9",
		},
		{
			name:             "both present and mismatched",
			values:           url.Values{"inbound_1": {"2"}, "sold_1": {"3"}, "closing_1": {"10"}},
			wantProblems:     1,
			wantSuggestClose: "9",
			wantSuggestSold:  "2",
		},
		{
			name:        "negative sold is allowed",
			values:      url.Values{"sold_1": {"-2"}},
			wantLines:   1,
			wantInbound: "0",
			wantClosing: "12",
		},
		{
			name:         "sold greater than opening plus inbound",
			values:       url.Values{"sold_1": {"11"}},
			wantProblems: 1,
		},
		{
			name:         "piece closing must be whole",
			values:       url.Values{"closing_1": {"1.5"}},
			wantProblems: 1,
		},
		{
			name:         "liter closing at most three decimals",
			values:       url.Values{"closing_2": {"1.2345"}},
			wantProblems: 1,
		},
		{
			name:         "negative inbound",
			values:       url.Values{"inbound_1": {"-1"}},
			wantProblems: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lines, problems := parseCountLines(tc.values, products)
			if len(problems) != tc.wantProblems {
				t.Fatalf("want %d problems, got %d: %+v", tc.wantProblems, len(problems), problems)
			}
			if len(lines) != tc.wantLines {
				t.Fatalf("want %d lines, got %d: %+v", tc.wantLines, len(lines), lines)
			}
			if tc.wantLines == 1 {
				if lines[0].Inbound != tc.wantInbound || lines[0].Closing != tc.wantClosing {
					t.Fatalf("line: want inbound %q closing %q, got %+v", tc.wantInbound, tc.wantClosing, lines[0])
				}
			}
			if tc.wantSuggestClose != "" {
				if problems[0].SuggestedClosing != tc.wantSuggestClose || problems[0].SuggestedSold != tc.wantSuggestSold {
					t.Fatalf("suggestions: want closing %q sold %q, got %+v", tc.wantSuggestClose, tc.wantSuggestSold, problems[0])
				}
			}
		})
	}
}

func TestParseCountLinesInvalidProductDoesNotBlockOthers(t *testing.T) {
	products := []db.ListStockCountEntryProductsRow{
		{ID: 1, Name: "Beer", Unit: productUnitPiece, Opening: "10.000"},
		{ID: 2, Name: "Wine", Unit: productUnitLiter, Opening: "2.500"},
	}

	lines, problems := parseCountLines(url.Values{
		"inbound_1": {"5"},
		"closing_2": {"1.2345"},
	}, products)

	if len(lines) != 1 || lines[0].ProductID != 1 {
		t.Fatalf("valid line must survive: %+v", lines)
	}
	if len(problems) != 1 || problems[0].ProductID != 2 {
		t.Fatalf("invalid line must be reported: %+v", problems)
	}
}

func TestSumLineSums(t *testing.T) {
	lines := []db.ListStockCountLinesRow{
		{LineSum: "4800.000"},
		{LineSum: "4265.600"},
		{LineSum: "-100.000"},
	}
	got, err := sumLineSums(lines)
	if err != nil {
		t.Fatalf("sum: %v", err)
	}
	if got != "8965.6" {
		t.Fatalf("want 8965.6, got %s", got)
	}

	if _, err := sumLineSums([]db.ListStockCountLinesRow{{LineSum: "not-a-number"}}); err == nil {
		t.Fatal("expected an error for an invalid line sum")
	}
}

func TestCountTemplateShowsSoldAndSuggestions(t *testing.T) {
	a := newTestApp(t)

	rec := httptest.NewRecorder()
	a.render(rec, 200, "count", countDetailData{
		Title:        "Stock count",
		Count:        db.GetStockCountRow{ID: 42, BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), WaiterNames: "Anna"},
		IsDraft:      true,
		CanEdit:      true,
		BusinessDate: "2026-12-07",
		WaiterNames:  "Anna",
		Products: []countEntryProduct{{
			ID:               7,
			Name:             "Beer",
			Unit:             productUnitPiece,
			Opening:          "10",
			Inbound:          "2",
			Sold:             "3",
			Closing:          "10",
			LineError:        "Beer: 10 + 2 - 3 = 9, but closing is 10.",
			SuggestedClosing: "9",
			SuggestedSold:    "2",
		}},
	})

	body := rec.Body.String()
	if !strings.Contains(body, `name="sold_7"`) {
		t.Fatal("sold input missing from rendered page")
	}
	if !strings.Contains(body, "Beer: 10 &#43; 2 - 3 = 9, but closing is 10.") {
		t.Fatalf("line error missing from rendered page")
	}
	if !strings.Contains(body, `data-fill="closing_7"`) || !strings.Contains(body, `data-fill="sold_7"`) {
		t.Fatalf("clickable suggestions missing from rendered page")
	}
}

func TestCountTemplateShowsConfirmButton(t *testing.T) {
	a := newTestApp(t)

	rec := httptest.NewRecorder()
	a.render(rec, 200, "count", countDetailData{
		Title:        "Stock count",
		Count:        db.GetStockCountRow{ID: 42, BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), WaiterNames: "Anna"},
		IsDraft:      true,
		CanEdit:      true,
		BusinessDate: "2026-12-07",
		WaiterNames:  "Anna",
		Warnings:     true,
		NeedsConfirm: true,
		Total:        "0",
	})

	body := rec.Body.String()
	if !strings.Contains(body, "Submit anyway") {
		t.Fatalf("confirm button missing from rendered page")
	}
	if !strings.Contains(body, "?confirm=1") {
		t.Fatalf("confirm button must override the form action")
	}
}

// The submitted view must read Opening, Inbound, Sold, Closing, like the entry
// form. A swapped header or cell silently attributes one value to the other.
func TestCountDisplayColumnsMatchInputOrder(t *testing.T) {
	a := newTestApp(t)

	rec := httptest.NewRecorder()
	a.render(rec, 200, "count", countDetailData{
		Title: "Stock count",
		Count: db.GetStockCountRow{ID: 42, BusinessDate: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), WaiterNames: "Anna"},
		Lines: []db.ListStockCountLinesRow{{
			ProductID:    7,
			Name:         "Beer",
			Unit:         productUnitPiece,
			Opening:      "40",
			Inbound:      "1",
			Sold:         "3",
			Closing:      "38",
			PricePerUnit: "10",
			LineSum:      "30",
		}},
		Total: "30",
	})

	body := rec.Body.String()

	soldHeader := strings.Index(body, ">Sold</th>")
	closingHeader := strings.Index(body, ">Closing</th>")
	if soldHeader < 0 || closingHeader < 0 || soldHeader > closingHeader {
		t.Fatalf("headers must read Sold then Closing, got sold=%d closing=%d", soldHeader, closingHeader)
	}

	rowStart := strings.Index(body, "<td>Beer</td>")
	if rowStart < 0 {
		t.Fatal("product row missing from rendered page")
	}
	rowEnd := strings.Index(body[rowStart:], "</tr>")
	if rowEnd < 0 {
		t.Fatal("product row is not closed")
	}
	row := body[rowStart : rowStart+rowEnd]

	soldCell := strings.Index(row, "<td>3</td>")
	closingCell := strings.Index(row, "<td>38</td>")
	if soldCell < 0 || closingCell < 0 || soldCell > closingCell {
		t.Fatalf("cells must read Sold then Closing, got sold=%d closing=%d in %q", soldCell, closingCell, row)
	}
}
