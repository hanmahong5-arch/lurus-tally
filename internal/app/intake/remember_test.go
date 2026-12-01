package intake

import (
	"context"
	"testing"

	"github.com/google/uuid"

	domain "github.com/hanmahong5-arch/lurus-tally/internal/domain/intake"
)

func (m *mem) PartnerTax(context.Context, uuid.UUID, uuid.UUID, string) (domain.TaxHold, error) {
	return m.hold, nil
}

func (m *mem) SetPartnerTax(_ context.Context, _, _ uuid.UUID, tax string) error {
	if m.saveErr != nil {
		return m.saveErr
	}
	m.saved = tax
	return nil
}

func TestRememberTax_WritesCanonicalSellerTax(t *testing.T) {
	store := newMem()
	id := uuid.New()
	store.docs[id] = &domain.Document{ID: id, Direction: domain.DirectionIn}
	store.hold = domain.TaxHold{Found: true, Supplier: true}
	svc := &Service{Repo: store}
	partner := uuid.New()
	code, err := svc.RememberTax(context.Background(), uuid.New(), id, partner, "9131 0000aaa", false)
	if err != nil || code != "saved" {
		t.Fatalf("code=%q err=%v", code, err)
	}
	if store.saved != "91310000AAA" {
		t.Fatalf("saved %q", store.saved)
	}
	store.saved = ""
	store.hold.Existing = "91310000AAA"
	code, err = svc.RememberTax(context.Background(), uuid.New(), id, partner, "91310000aaa", false)
	if err != nil || code != "" || store.saved != "" {
		t.Fatalf("same code=%q saved=%q err=%v", code, store.saved, err)
	}
	store.docs[id].Direction = domain.DirectionOut
	code, err = svc.RememberTax(context.Background(), uuid.New(), id, partner, "91310000AAA", false)
	if err == nil || code != "tax_not_incoming" || store.saved != "" {
		t.Fatalf("outgoing code=%q saved=%q err=%v", code, store.saved, err)
	}
}
