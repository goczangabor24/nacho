package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/gaborgoczan/nacho/internal/auth"
	"github.com/gaborgoczan/nacho/internal/db"
)

const (
	productUnitPiece = "piece"
	productUnitLiter = "liter"

	maxProductNameLen = 80
)

var (
	// Whole currency units only: up to 12 integer digits, no decimals.
	productPricePattern = regexp.MustCompile(`^\d{1,12}$`)
	// Up to 9 integer digits: fits numeric(12, 3) used for stock quantities.
	productPieceStockPattern = regexp.MustCompile(`^\d{1,9}$`)
	productLiterStockPattern = regexp.MustCompile(`^\d{1,9}(\.\d{1,3})?$`)
)

type productsData struct {
	Title     string
	User      auth.Session
	Products  []db.Product
	Notice    string
	CanDelete bool
}

type productForm struct {
	Name         string
	Unit         string
	PricePerUnit string
	InitialStock string
}

type productFormData struct {
	Title         string
	User          auth.Session
	Error         string
	Form          productForm
	IsEdit        bool
	ProductID     int64
	CanChangeUnit bool
}

type productDeleteData struct {
	Title   string
	User    auth.Session
	Product db.Product
	Error   string
}

func (a *app) productsPage(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("productsPage: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	products, err := a.queries.ListProducts(r.Context())
	if err != nil {
		log.Printf("products: list: %v", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	var notice string
	switch r.URL.Query().Get("saved") {
	case "created":
		notice = "Product created."
	case "updated":
		notice = "Product updated."
	case "active":
		notice = "Product status updated."
	case "deleted":
		notice = "Product deleted."
	}

	a.render(w, http.StatusOK, "products", productsData{
		Title:     "Products",
		User:      sess,
		Products:  products,
		Notice:    notice,
		CanDelete: sess.Role == auth.RoleAdmin,
	})
}

func (a *app) productNewPage(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("productNewPage: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	a.render(w, http.StatusOK, "product_form", productFormData{
		Title: "New product",
		User:  sess,
		Form: productForm{
			Unit:         productUnitPiece,
			InitialStock: "0",
		},
	})
}

func (a *app) productCreate(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("productCreate: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	data := productFormData{
		Title: "New product",
		User:  sess,
		Form: productForm{
			Unit:         productUnitPiece,
			InitialStock: "0",
		},
	}

	form, ok := a.readProductForm(w, r, data, "", false)
	if !ok {
		return
	}

	taken, err := a.productNameTaken(r.Context(), form.Name, 0)
	if err != nil {
		log.Printf("products: check name: %v", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if taken {
		data.Form = form
		data.Error = "A product with that name already exists."
		a.render(w, http.StatusBadRequest, "product_form", data)
		return
	}

	_, err = a.queries.CreateProduct(r.Context(), db.CreateProductParams{
		Name:         form.Name,
		Unit:         form.Unit,
		PricePerUnit: form.PricePerUnit,
		InitialStock: form.InitialStock,
		ActorID:      actorID(sess),
	})
	if err != nil {
		if isUniqueViolation(err) {
			data.Form = form
			data.Error = "A product with that name already exists."
			a.render(w, http.StatusBadRequest, "product_form", data)
			return
		}
		log.Printf("products: create: %v", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/products?saved=created", http.StatusSeeOther)
}

func (a *app) productEditPage(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("productEditPage: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	product, ok := a.productOr404(w, r)
	if !ok {
		return
	}

	a.render(w, http.StatusOK, "product_form", productFormData{
		Title:         "Edit product",
		User:          sess,
		IsEdit:        true,
		ProductID:     product.ID,
		CanChangeUnit: canChangeProductUnit(sess),
		Form: productForm{
			Name:         product.Name,
			Unit:         product.Unit,
			PricePerUnit: product.PricePerUnit,
			InitialStock: product.InitialStock,
		},
	})
}

func (a *app) productUpdate(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("productUpdate: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	product, ok := a.productOr404(w, r)
	if !ok {
		return
	}

	data := productFormData{
		Title:         "Edit product",
		User:          sess,
		IsEdit:        true,
		ProductID:     product.ID,
		CanChangeUnit: canChangeProductUnit(sess),
	}

	form, ok := a.readProductForm(w, r, data, product.Unit, data.CanChangeUnit)
	if !ok {
		return
	}

	if form.Unit != product.Unit || !sameQuantity(form.InitialStock, product.InitialStock) {
		used, err := a.queries.ProductHasSubmittedStock(r.Context(), product.ID)
		if err != nil {
			log.Printf("products: check stock history %d: %v", product.ID, err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		if used {
			data.Form = form
			if form.Unit != product.Unit {
				data.Error = "The unit can no longer be changed because this product has submitted stock counts."
			} else {
				data.Error = "Initial stock can no longer be changed because this product has submitted stock counts."
			}
			a.render(w, http.StatusBadRequest, "product_form", data)
			return
		}
	}

	taken, err := a.productNameTaken(r.Context(), form.Name, product.ID)
	if err != nil {
		log.Printf("products: check name: %v", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if taken {
		data.Form = form
		data.Error = "A product with that name already exists."
		a.render(w, http.StatusBadRequest, "product_form", data)
		return
	}

	err = a.queries.UpdateProduct(r.Context(), db.UpdateProductParams{
		Name:         form.Name,
		Unit:         form.Unit,
		PricePerUnit: form.PricePerUnit,
		InitialStock: form.InitialStock,
		ActorID:      actorID(sess),
		ID:           product.ID,
	})
	if err != nil {
		if isUniqueViolation(err) {
			data.Form = form
			data.Error = "A product with that name already exists."
			a.render(w, http.StatusBadRequest, "product_form", data)
			return
		}
		log.Printf("products: update %d: %v", product.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/products?saved=updated", http.StatusSeeOther)
}

func (a *app) productToggleActive(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("productToggleActive: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	product, ok := a.productOr404(w, r)
	if !ok {
		return
	}

	err := a.queries.SetProductActive(r.Context(), db.SetProductActiveParams{
		Active:  !product.Active,
		ActorID: actorID(sess),
		ID:      product.ID,
	})
	if err != nil {
		log.Printf("products: toggle %d: %v", product.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/products?saved=active", http.StatusSeeOther)
}

func (a *app) productDeletePage(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("productDeletePage: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	product, ok := a.productOr404(w, r)
	if !ok {
		return
	}

	a.render(w, http.StatusOK, "product_delete", productDeleteData{
		Title:   "Delete product",
		User:    sess,
		Product: product,
	})
}

func (a *app) productDelete(w http.ResponseWriter, r *http.Request) {
	sess, ok := userFromContext(r.Context())
	if !ok {
		log.Print("productDelete: no session in context; route is missing requireAuth")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	product, ok := a.productOr404(w, r)
	if !ok {
		return
	}

	err := a.queries.DeleteProduct(r.Context(), product.ID)
	if err != nil {
		if isForeignKeyViolation(err) {
			a.render(w, http.StatusConflict, "product_delete", productDeleteData{
				Title:   "Delete product",
				User:    sess,
				Product: product,
				Error:   "This product is used by a stock count and cannot be deleted. Deactivate it instead.",
			})
			return
		}
		log.Printf("products: delete %d: %v", product.ID, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/products?saved=deleted", http.StatusSeeOther)
}

// readProductForm parses, validates, and re-renders the form on failure. When a
// storedUnit is given, a different posted unit is rejected unless canChangeUnit
// is true; managers keep the stored unit (used to keep units admin-only).
func (a *app) readProductForm(w http.ResponseWriter, r *http.Request, data productFormData, storedUnit string, canChangeUnit bool) (productForm, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		data.Error = "Could not read that form. Please try again."
		a.render(w, http.StatusBadRequest, "product_form", data)
		return productForm{}, false
	}

	form := productForm{
		Name:         r.PostFormValue("name"),
		Unit:         r.PostFormValue("unit"),
		PricePerUnit: r.PostFormValue("price_per_unit"),
		InitialStock: r.PostFormValue("initial_stock"),
	}
	if storedUnit != "" && !canChangeUnit {
		if strings.TrimSpace(form.Unit) != storedUnit {
			data.Form = form
			data.Error = "Only an admin can change the unit of measure."
			a.render(w, http.StatusForbidden, "product_form", data)
			return productForm{}, false
		}
		form.Unit = storedUnit
	}

	form, err := validateProductForm(form)
	if err != nil {
		data.Form = form
		data.Error = err.Error()
		a.render(w, http.StatusBadRequest, "product_form", data)
		return productForm{}, false
	}

	return form, true
}

func validateProductForm(form productForm) (productForm, error) {
	form.Name = strings.TrimSpace(form.Name)
	form.Unit = strings.TrimSpace(form.Unit)
	form.PricePerUnit = strings.TrimSpace(form.PricePerUnit)
	form.InitialStock = normalizeQuantity(form.InitialStock)

	if form.Name == "" {
		return form, errors.New("Enter a product name.")
	}
	if utf8.RuneCountInString(form.Name) > maxProductNameLen {
		return form, errors.New("Product name is too long (80 characters maximum).")
	}

	switch form.Unit {
	case productUnitPiece, productUnitLiter:
	default:
		return form, errors.New("Choose a unit: pieces or liters.")
	}

	if form.PricePerUnit == "" {
		return form, errors.New("Enter a price per unit.")
	}
	if !productPricePattern.MatchString(form.PricePerUnit) {
		return form, errors.New("Price must be a whole number, with no decimals.")
	}

	if form.InitialStock == "" {
		form.InitialStock = "0"
	}
	if form.Unit == productUnitPiece {
		if !productPieceStockPattern.MatchString(form.InitialStock) {
			return form, errors.New("Initial stock for pieces must be a whole number.")
		}
	} else if !productLiterStockPattern.MatchString(form.InitialStock) {
		return form, errors.New("Initial stock for liters must be a number with up to 3 decimals.")
	}

	return form, nil
}

// normalizeQuantity accepts a comma as the decimal separator, so tablet
// keyboards set to a comma locale still work. Stored values use a dot.
func normalizeQuantity(value string) string {
	return strings.ReplaceAll(strings.TrimSpace(value), ",", ".")
}

// formatQuantity trims the insignificant zeros PostgreSQL adds to numeric
// stock values, so numeric(12, 3) shows "12" instead of "12.000".
func formatQuantity(value string) string {
	if !strings.Contains(value, ".") {
		return value
	}
	value = strings.TrimRight(value, "0")
	value = strings.TrimRight(value, ".")
	if value == "" || value == "-0" {
		return "0"
	}
	return value
}

// sameQuantity compares two numeric strings without caring about formatting,
// so "10" and "10.000" count as the same stock level.
func sameQuantity(a, b string) bool {
	left, leftOK := new(big.Rat).SetString(a)
	right, rightOK := new(big.Rat).SetString(b)
	if !leftOK || !rightOK {
		return a == b
	}
	return left.Cmp(right) == 0
}

func (a *app) productNameTaken(ctx context.Context, name string, exceptID int64) (bool, error) {
	existing, err := a.queries.GetProductByName(ctx, name)
	switch {
	case err == nil:
		return existing.ID != exceptID, nil
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	default:
		return false, err
	}
}

func (a *app) productOr404(w http.ResponseWriter, r *http.Request) (db.Product, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return db.Product{}, false
	}

	product, err := a.queries.GetProduct(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return db.Product{}, false
	}
	if err != nil {
		log.Printf("products: get %d: %v", id, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return db.Product{}, false
	}

	return product, true
}

func actorID(sess auth.Session) sql.NullInt64 {
	return sql.NullInt64{Int64: sess.UserID, Valid: true}
}

func canChangeProductUnit(sess auth.Session) bool {
	return sess.Role == auth.RoleAdmin
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}
