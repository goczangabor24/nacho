package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gaborgoczan/nacho/internal/auth"
)

func TestCanChangeProductUnit(t *testing.T) {
	if !canChangeProductUnit(auth.Session{Role: auth.RoleAdmin}) {
		t.Fatal("admins must be allowed to change units")
	}
	for _, role := range []string{auth.RoleManager, auth.RoleWaiter, ""} {
		if canChangeProductUnit(auth.Session{Role: role}) {
			t.Fatalf("role %q must not change units", role)
		}
	}
}

func TestReadProductFormRejectsManagerUnitChange(t *testing.T) {
	a := newTestApp(t)

	rec := httptest.NewRecorder()
	req := productFormRequest(t, url.Values{
		"name":           {"Beer"},
		"unit":           {"liter"},
		"price_per_unit": {"3"},
		"initial_stock":  {"1.5"},
	})

	if _, ok := a.readProductForm(rec, req, productFormData{IsEdit: true, ProductID: 1}, "piece", false); ok {
		t.Fatal("manager unit change must be rejected")
	}
	if rec.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Only an admin can change the unit of measure.") {
		t.Fatalf("missing explanation in body: %s", rec.Body.String())
	}
}

func TestReadProductFormAllowsAdminUnitChange(t *testing.T) {
	a := newTestApp(t)

	rec := httptest.NewRecorder()
	req := productFormRequest(t, url.Values{
		"name":           {"Beer"},
		"unit":           {"liter"},
		"price_per_unit": {"3"},
		"initial_stock":  {"1.5"},
	})

	form, ok := a.readProductForm(rec, req, productFormData{IsEdit: true, ProductID: 1}, "piece", true)
	if !ok {
		t.Fatalf("admin unit change must be accepted, got status %d", rec.Code)
	}
	if form.Unit != "liter" {
		t.Fatalf("unit: want liter, got %q", form.Unit)
	}
}

func productFormRequest(t *testing.T, values url.Values) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/products/1", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return req
}

func newTestApp(t *testing.T) *app {
	t.Helper()
	pages, err := loadPages()
	if err != nil {
		t.Fatalf("load pages: %v", err)
	}
	return &app{pages: pages}
}

func TestFormatQuantity(t *testing.T) {
	tests := map[string]string{
		"12.000": "12",
		"1.500":  "1.5",
		"0.750":  "0.75",
		"0.000":  "0",
		"12":     "12",
		"1.234":  "1.234",
	}
	for in, want := range tests {
		if got := formatQuantity(in); got != want {
			t.Errorf("formatQuantity(%q): want %q, got %q", in, want, got)
		}
	}
}

func TestSameQuantity(t *testing.T) {
	tests := []struct {
		left, right string
		want        bool
	}{
		{"10", "10.000", true},
		{"10.5", "10.500", true},
		{"010.5", "10.5", true},
		{"0", "0.000", true},
		{"10", "10.001", false},
	}
	for _, tc := range tests {
		if got := sameQuantity(tc.left, tc.right); got != tc.want {
			t.Errorf("sameQuantity(%q, %q): want %t, got %t", tc.left, tc.right, tc.want, got)
		}
	}
}

func TestValidateProductForm(t *testing.T) {
	tests := []struct {
		name    string
		in      productForm
		wantErr bool
	}{
		{
			name: "piece product",
			in:   productForm{Name: "Beer", Unit: "piece", PricePerUnit: "3", InitialStock: "12"},
		},
		{
			name: "liter product",
			in:   productForm{Name: "House wine", Unit: "liter", PricePerUnit: "14800", InitialStock: "1.5"},
		},
		{
			name: "blank initial stock defaults to zero",
			in:   productForm{Name: "Water", Unit: "piece", PricePerUnit: "1", InitialStock: ""},
		},
		{
			name: "name is trimmed",
			in:   productForm{Name: "  Cola  ", Unit: "piece", PricePerUnit: "1", InitialStock: "0"},
		},
		{
			name:    "empty name",
			in:      productForm{Name: "   ", Unit: "piece", PricePerUnit: "1", InitialStock: "0"},
			wantErr: true,
		},
		{
			name:    "unknown unit",
			in:      productForm{Name: "Mystery", Unit: "keg", PricePerUnit: "1", InitialStock: "0"},
			wantErr: true,
		},
		{
			name:    "negative price",
			in:      productForm{Name: "Beer", Unit: "piece", PricePerUnit: "-1", InitialStock: "0"},
			wantErr: true,
		},
		{
			name:    "price with decimals",
			in:      productForm{Name: "Beer", Unit: "piece", PricePerUnit: "2.5", InitialStock: "0"},
			wantErr: true,
		},
		{
			name:    "price with comma",
			in:      productForm{Name: "Beer", Unit: "piece", PricePerUnit: "2,50", InitialStock: "0"},
			wantErr: true,
		},
		{
			name:    "piece stock must be whole",
			in:      productForm{Name: "Beer", Unit: "piece", PricePerUnit: "2", InitialStock: "1.5"},
			wantErr: true,
		},
		{
			name:    "liter stock with four decimals",
			in:      productForm{Name: "Wine", Unit: "liter", PricePerUnit: "9", InitialStock: "1.2345"},
			wantErr: true,
		},
		{
			name:    "negative stock",
			in:      productForm{Name: "Wine", Unit: "liter", PricePerUnit: "9", InitialStock: "-1"},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validateProductForm(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got form %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.InitialStock == "" {
				t.Fatal("initial stock must not be blank after validation")
			}
			if got.Name != strings.TrimSpace(tc.in.Name) {
				t.Fatalf("name not trimmed: %q", got.Name)
			}
		})
	}
}
