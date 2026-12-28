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
	verifier, ok := o.memory.(paymentVerifier)
	if !ok {
		return nil, memorusclient.ErrUnavailable
	}
	return o.readPayment(ctx, shop, customer, verifier.VerifyHandoff, revision)
}

type paymentClaimer interface {
	ClaimHandoff(context.Context, string, string, string, string) (*memorusclient.VerifiedHandoff, error)
}

func (o *Orchestrator) WithPaymentInbox() *Orchestrator {
	o.paymentInbox = true
	return o
}

// ClaimPaymentHandoff accepts only the server-selected Forge source.
func (o *Orchestrator) ClaimPaymentHandoff(ctx context.Context, shop, customer uuid.UUID) (*memorusclient.VerifiedHandoff, error) {
	client, ok := o.memory.(paymentClaimer)
	if !ok || !o.paymentInbox {
		return nil, memorusclient.ErrUnavailable
	}
	return o.readPayment(ctx, shop, customer, client.ClaimHandoff, "forge")
}

type paymentRead func(context.Context, string, string, string, string) (*memorusclient.VerifiedHandoff, error)

func (o *Orchestrator) readPayment(ctx context.Context, shop, customer uuid.UUID, read paymentRead, arg string) (*memorusclient.VerifiedHandoff, error) {
	lookup, canLookup := o.customers.(activeCustomerLookup)
	if !o.paymentHandoff || !canLookup || costHidden(ctx) || shop == uuid.Nil || customer == uuid.Nil {
		return nil, memorusclient.ErrUnavailable
	}
	active, err := lookup.ActiveCustomer(ctx, shop, customer)
	if err != nil {
		return nil, memorusclient.ErrUnavailable
	}
	if !active {
		return nil, memorusclient.ErrStaleHandoff
	}
	proof, err := read(ctx, shop.String(), CustomerSubject(customer), "payment_method", arg)
	if err != nil {
		return nil, err
	}
	if proof == nil || len(proof.EvidenceIDs) != 1 {
		return nil, memorusclient.ErrUnavailable
	}
	return proof, nil
}
