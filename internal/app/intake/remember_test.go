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
	if err := svc.RememberTax(context.Background(), uuid.New(), id, partner, "9131 0000aaa", false); err != nil {
		t.Fatal(err)
	}
	if store.saved != "91310000AAA" {
		t.Fatalf("saved %q", store.saved)
	}
	store.saved = ""
	store.docs[id].Direction = domain.DirectionOut
	if err := svc.RememberTax(context.Background(), uuid.New(), id, partner, "91310000AAA", false); err == nil || store.saved != "" {
		t.Fatalf("outgoing wrote %q err %v", store.saved, err)
	}
}
