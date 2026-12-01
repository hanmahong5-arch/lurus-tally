package intake

import (
	"context"
	"errors"

	"github.com/google/uuid"

	domain "github.com/hanmahong5-arch/lurus-tally/internal/domain/intake"
)

// RememberTax writes a seller tax number onto the chosen supplier.
// raw is what the reviewer typed; an empty raw falls back to the captured number.
func (s *Service) RememberTax(ctx context.Context, tenant, docID, partner uuid.UUID, raw string, replace bool) error {
	doc, err := s.Repo.Get(ctx, tenant, docID)
	if err != nil {
		return err
	}
	tax := domain.NormalizeTaxNo(raw)
	if tax == "" {
		tax = domain.NormalizeTaxNo(doc.SellerTaxNo)
	}
	hold, err := s.Repo.PartnerTax(ctx, tenant, partner, tax)
	if err != nil {
		return err
	}
	next, write, err := domain.RememberTax(doc.Direction, tax, hold, replace)
	if err != nil || !write {
		return err
	}
	if err := s.Repo.SetPartnerTax(ctx, tenant, partner, next); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return domain.TaxFail(domain.ErrNotFound, "tax_partner_missing", "找不到这家供应商")
		}
		return err
	}
	return nil
}
