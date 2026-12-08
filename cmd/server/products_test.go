package main

import (
	"strings"
	"testing"
)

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
