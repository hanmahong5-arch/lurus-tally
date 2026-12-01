package intake

import (
	"context"
	"errors"

	"github.com/google/uuid"

	domain "github.com/hanmahong5-arch/lurus-tally/internal/domain/intake"
)

// RememberTax writes a seller tax number onto the chosen supplier.
// An empty raw falls back to the captured number. The code is saved when a number is stored, empty when that number is already canonical, or the refusal code.
func (s *Service) RememberTax(ctx context.Context, tenant, docID, partner uuid.UUID, raw string, replace bool) (string, error) {
	doc, err := s.Repo.Get(ctx, tenant, docID)
	if err != nil {
		return "", err
	}
	tax := domain.NormalizeTaxNo(raw)
	if tax == "" {
		tax = domain.NormalizeTaxNo(doc.SellerTaxNo)
	}
	hold, err := s.Repo.PartnerTax(ctx, tenant, partner, tax)
	if err != nil {
		return "", err
	}
	next, write, err := domain.RememberTax(doc.Direction, tax, hold, replace)
	if err != nil {
		var taxErr *domain.TaxError
		if errors.As(err, &taxErr) {
			return taxErr.Code, err
		}
		return "", err
	}
	if !write {
		return "", nil
	}
	if err := s.Repo.SetPartnerTax(ctx, tenant, partner, next); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			fail := domain.TaxFail(domain.ErrNotFound, "tax_partner_missing", "找不到这家供应商")
			return fail.Code, fail
		}
		return "", err
	}
	return "saved", nil
}
