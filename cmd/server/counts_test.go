package main

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gaborgoczan/nacho/internal/auth"
	"github.com/gaborgoczan/nacho/internal/db"
)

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
		{ID: 1, Name: "Beer", Unit: productUnitPiece},
		{ID: 2, Name: "Wine", Unit: productUnitLiter},
	}

	tests := []struct {
		name      string
		values    url.Values
		wantLines int
		wantErr   bool
	}{
		{
			name:      "blank skips product",
			values:    url.Values{},
			wantLines: 0,
		},
		{
			name:      "closing only defaults inbound to zero",
			values:    url.Values{"closing_1": {"8"}},
			wantLines: 1,
		},
		{
			name:      "liter three decimals",
			values:    url.Values{"inbound_2": {"0.125"}, "closing_2": {"1.5"}},
			wantLines: 1,
		},
		{
			name:    "inbound without closing",
			values:  url.Values{"inbound_1": {"2"}},
			wantErr: true,
		},
		{
			name:    "piece closing must be whole",
			values:  url.Values{"closing_1": {"1.5"}},
			wantErr: true,
		},
		{
			name:    "liter four decimals",
			values:  url.Values{"closing_2": {"1.2345"}},
			wantErr: true,
		},
		{
			name:    "negative",
			values:  url.Values{"closing_1": {"-1"}},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lines, message := parseCountLines(tc.values, products)
			if tc.wantErr {
				if message == "" {
					t.Fatalf("expected an error, got %+v", lines)
				}
				return
			}
			if message != "" {
				t.Fatalf("unexpected error: %s", message)
			}
			if len(lines) != tc.wantLines {
				t.Fatalf("want %d lines, got %d: %+v", tc.wantLines, len(lines), lines)
			}
		})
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
