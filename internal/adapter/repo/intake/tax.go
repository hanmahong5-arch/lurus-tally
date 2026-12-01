package intake

import (
	"context"
	"database/sql"
	"errors"

	"github.com/google/uuid"

	domain "github.com/hanmahong5-arch/lurus-tally/internal/domain/intake"
)

func (r *Repo) PartnerTax(ctx context.Context, tenant, id uuid.UUID, tax string) (domain.TaxHold, error) {
	var existing, kind string
	var other bool
	err := r.q(ctx).QueryRowContext(ctx, `
		SELECT COALESCE(tax_no, ''), partner_type,
			EXISTS (
				SELECT 1 FROM tally.partner o
				WHERE o.tenant_id = $1 AND o.deleted_at IS NULL AND o.id <> $2
				  AND replace(upper(btrim(o.tax_no)), ' ', '') = $3
			)
		FROM tally.partner
		WHERE tenant_id = $1 AND id = $2 AND deleted_at IS NULL`, tenant, id, tax).Scan(&existing, &kind, &other)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.TaxHold{}, nil
	}
	if err != nil {
		return domain.TaxHold{}, err
	}
	return domain.TaxHold{
		Found:        true,
		Supplier:     kind == "supplier" || kind == "both",
		Existing:     existing,
		TakenByOther: other,
	}, nil
}

func (r *Repo) SetPartnerTax(ctx context.Context, tenant, id uuid.UUID, tax string) error {
	res, err := r.q(ctx).ExecContext(ctx, `
		UPDATE tally.partner
		SET tax_no = $3, updated_at = now()
		WHERE tenant_id = $1 AND id = $2 AND deleted_at IS NULL
		  AND partner_type IN ('supplier', 'both')`, tenant, id, tax)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}
