package ai

import (
	"context"

	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
)

type paymentVerifier interface {
	VerifyHandoff(context.Context, string, string, string, string) (*memorusclient.VerifiedHandoff, error)
}
type activeCustomerLookup interface {
	ActiveCustomer(context.Context, uuid.UUID, uuid.UUID) (bool, error)
}

// WithPaymentHandoff opts in to recipient-bound payment verification at startup.
func (o *Orchestrator) WithPaymentHandoff() *Orchestrator {
	o.paymentHandoff = true
	return o
}

// VerifyPaymentHandoff never invokes retrieval or the model.
func (o *Orchestrator) VerifyPaymentHandoff(ctx context.Context, shop, customer uuid.UUID, revision string) (*memorusclient.VerifiedHandoff, error) {
	verifier, canVerify := o.memory.(paymentVerifier)
	lookup, canLookup := o.customers.(activeCustomerLookup)
	if !o.paymentHandoff || !canVerify || !canLookup || costHidden(ctx) || shop == uuid.Nil || customer == uuid.Nil {
		return nil, memorusclient.ErrUnavailable
	}
	active, err := lookup.ActiveCustomer(ctx, shop, customer)
	if err != nil {
		return nil, memorusclient.ErrUnavailable
	}
	if !active {
		return nil, memorusclient.ErrStaleHandoff
	}
	proof, err := verifier.VerifyHandoff(ctx, shop.String(), CustomerSubject(customer), "payment_method", revision)
	if err != nil {
		return nil, err
	}
	if proof == nil || len(proof.EvidenceIDs) != 1 {
		return nil, memorusclient.ErrUnavailable
	}
	return proof, nil
}
