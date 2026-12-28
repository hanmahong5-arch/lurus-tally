package ai

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
)

type slotEraser interface {
	ForgetSlot(context.Context, string, string, string) (*memorusclient.ForgetResult, error)
}

var (
	ErrUnknownAttribute  = errors.New("unknown customer attribute")
	ErrInactiveBuyer     = errors.New("active customer not found")
	ErrForgetUnconfirmed = errors.New("forget result unknown")
)

func (o *Orchestrator) WithCustomerForget() *Orchestrator {
	o.customerForget = true
	return o
}

// ForgetCustomerSlot is a direct owner action, deliberately absent from model tools.
// Record intent before sending the single destructive request. A lost reply
// requires reconciliation and must not trigger another deletion.
func (o *Orchestrator) ForgetCustomerSlot(ctx context.Context, shop, actor, customer uuid.UUID, slot string) (*memorusclient.ForgetResult, error) {
	if _, ok := customerSlot(slot); !ok {
		return nil, ErrUnknownAttribute
	}
	lookup, canLookup := o.customers.(activeCustomerLookup)
	client, canForget := o.memory.(slotEraser)
	if !o.customerForget || !canLookup || !canForget || o.audit == nil || costHidden(ctx) || shop == uuid.Nil || actor == uuid.Nil || customer == uuid.Nil {
		return nil, memorusclient.ErrUnavailable
	}
	active, err := lookup.ActiveCustomer(ctx, shop, customer)
	if err != nil {
		return nil, memorusclient.ErrUnavailable
	}
	if !active {
		return nil, ErrInactiveBuyer
	}
	requestID := uuid.NewString()
	record := func(action string, result *memorusclient.ForgetResult) error {
		payload := map[string]any{"attribute": slot, "request_id": requestID}
		if result != nil {
			payload["erased"] = result.Erased
			payload["receipt_sha256"] = result.ReceiptSHA256
		}
		return o.audit.Write(ctx, AuditRecord{TenantID: shop, ActorID: actor, Action: action, TargetKind: "partner", TargetID: customer.String(), Payload: payload})
	}
	if record("ai.memory.forget_requested", nil) != nil {
		return nil, memorusclient.ErrUnavailable
	}
	result, err := client.ForgetSlot(ctx, shop.String(), CustomerSubject(customer), slot)
	if err != nil || result == nil {
		_ = record("ai.memory.forget_unconfirmed", nil)
		return nil, ErrForgetUnconfirmed
	}
	if record("ai.memory.forget_completed", result) != nil {
		// Completion is known even if the activity log needs reconciliation.
		return result, ErrForgetUnconfirmed
	}
	return result, nil
}
