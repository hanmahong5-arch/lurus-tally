package ai

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
)

type OwnerCheck func(context.Context, uuid.UUID, string) (bool, error)
type slotReader interface {
	SlotSource(context.Context, string, string, string, string) (*memorusclient.SlotProof, error)
	SlotEvidence(context.Context, string, string, string) (*memorusclient.SlotProof, error)
}

var ErrReviewDenied = errors.New("customer evidence access denied")

func (o *Orchestrator) WithCustomerReview(check OwnerCheck) *Orchestrator {
	o.customerReview = check
	return o
}

// CustomerEvidence returns a single current structured assertion without model
// generation or a fallback search. Recheck access after the network round trip.
func (o *Orchestrator) CustomerEvidence(ctx context.Context, shop uuid.UUID, sub string, customer uuid.UUID, attribute, expectedID string) (*memorusclient.SlotProof, error) {
	slot, ok := customerSlot(attribute)
	if !ok || !slot.Single {
		return nil, ErrUnknownAttribute
	}
	reader, ok := o.memory.(slotReader)
	if !ok {
		return nil, memorusclient.ErrUnavailable
	}
	if err := o.checkCustomerAccess(ctx, shop, sub, customer); err != nil {
		return nil, err
	}
	var proof *memorusclient.SlotProof
	var err error
	if expectedID != "" {
		proof, err = reader.SlotSource(ctx, shop.String(), CustomerSubject(customer), slot.ID, expectedID)
	} else {
		proof, err = reader.SlotEvidence(ctx, shop.String(), CustomerSubject(customer), slot.ID)
	}
	if err != nil || proof == nil {
		return nil, memorusclient.ErrUnavailable
	}
	if err := o.checkCustomerAccess(ctx, shop, sub, customer); err != nil {
		return nil, err
	}
	return proof, nil
}

// Use live membership and buyer status for both review and correction.
func (o *Orchestrator) checkCustomerAccess(ctx context.Context, shop uuid.UUID, sub string, customer uuid.UUID) error {
	lookup, ok := o.customers.(activeCustomerLookup)
	if o.customerReview == nil || !ok || costHidden(ctx) || shop == uuid.Nil || customer == uuid.Nil || strings.TrimSpace(sub) == "" {
		return memorusclient.ErrUnavailable
	}
	owner, err := o.customerReview(ctx, shop, sub)
	if err != nil {
		return memorusclient.ErrUnavailable
	}
	if !owner {
		return ErrReviewDenied
	}
	active, err := lookup.ActiveCustomer(ctx, shop, customer)
	if err != nil {
		return memorusclient.ErrUnavailable
	}
	if !active {
		return ErrInactiveBuyer
	}
	return nil
}
