package intake

import (
	"strings"
	"unicode/utf8"
)

const maxTaxNo = 32

// NormalizeTaxNo is the seller tax number stored on a supplier and matched later.
func NormalizeTaxNo(raw string) string {
	return strings.ToUpper(strings.Join(strings.Fields(raw), ""))
}

// TaxHold is the supplier row a captured seller tax number would be written onto.
type TaxHold struct {
	Found        bool
	Supplier     bool
	Existing     string
	TakenByOther bool
}

// TaxError is a refusal to store a seller tax number. Code is the HTTP error field.
type TaxError struct {
	Code string
	Text string
	Base error
}

func (e *TaxError) Error() string {
	if e == nil {
		return ""
	}
	return e.Text
}

func (e *TaxError) Unwrap() error { return e.Base }

// TaxFail builds a refusal the handler can show as-is.
func TaxFail(base error, code, text string) *TaxError {
	return &TaxError{Code: code, Text: text, Base: base}
}

// RememberTax decides whether the captured seller tax number may be stored.
// Outgoing invoices name this shop, so their tax number is not written onto a customer.
// write is false when the supplier already has this number in canonical form.
func RememberTax(direction, raw string, hold TaxHold, replace bool) (tax string, write bool, err error) {
	if direction != DirectionIn {
		return "", false, TaxFail(ErrValidation, "tax_not_incoming", "销项发票上的税号是本店的，不记到客户名下")
	}
	tax = NormalizeTaxNo(raw)
	if tax == "" || utf8.RuneCountInString(tax) > maxTaxNo {
		return "", false, TaxFail(ErrValidation, "tax_missing", "这张收件没有可用的销方税号")
	}
	if !hold.Found {
		return "", false, TaxFail(ErrNotFound, "tax_partner_missing", "找不到这家供应商")
	}
	if !hold.Supplier {
		return "", false, TaxFail(ErrValidation, "tax_not_supplier", "这家不是供应商")
	}
	if hold.TakenByOther {
		return "", false, TaxFail(ErrConflict, "tax_taken", "这个税号已经记在别的往来单位上")
	}
	existing := NormalizeTaxNo(hold.Existing)
	if existing == tax {
		return tax, hold.Existing != tax, nil
	}
	if existing != "" && !replace {
		return "", false, TaxFail(ErrConflict, "tax_different", "这家供应商已经记了另一个税号")
	}
	return tax, true, nil
}
