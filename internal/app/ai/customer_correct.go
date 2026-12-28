package ai

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/domain/team"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
)

type slotCorrector interface {
	slotReader
	CorrectSlot(context.Context, string, string, string, memorusclient.Correction) (*memorusclient.CorrectionResult, error)
}

var ErrInvalidCorrection = errors.New("invalid customer correction")

func (o *Orchestrator) WithCustomerCorrect() *Orchestrator {
	o.customerCorrect = true
	return o
}

// CorrectCustomerSlot is a direct owner action, never a model tool.
// The storage engine compares ID and value at write time. Only acknowledge
// success after an independent read confirms the new assertion.
func (o *Orchestrator) CorrectCustomerSlot(ctx context.Context, shop uuid.UUID, sub string, customer uuid.UUID, attribute string, patch memorusclient.Correction) (*memorusclient.CorrectionResult, error) {
	slot, ok := customerSlot(attribute)
	if !ok || !slot.Single || !patch.Valid() {
		return nil, ErrInvalidCorrection
	}
	actor := team.ActorIDFromSubject(sub)
	client, ok := o.memory.(slotCorrector)
	if !ok || !o.customerCorrect || o.audit == nil || actor == uuid.Nil {
		return nil, memorusclient.ErrUnavailable
	}
	if err := o.checkCustomerAccess(ctx, shop, sub, customer); err != nil {
		return nil, err
	}
	requestID := uuid.NewString()
	record := func(action string) error {
		return o.audit.Write(ctx, AuditRecord{TenantID: shop, ActorID: actor, TargetKind: "partner", TargetID: customer.String(), Action: "ai.memory.correct_" + action, Payload: map[string]any{"attribute": slot.ID, "request_id": requestID}})
	}
	if record("requested") != nil {
		return nil, memorusclient.ErrUnavailable
	}

	unconfirmed := func() (*memorusclient.CorrectionResult, error) {
		_ = record("unconfirmed")
		return nil, memorusclient.ErrUnavailable
	}
	result, err := client.CorrectSlot(ctx, shop.String(), CustomerSubject(customer), slot.ID, patch)
	if err != nil || result == nil {
		return unconfirmed()
	}
	switch result.Status {
	case "changed":
		if result.EvidenceID != "" || o.checkCustomerAccess(ctx, shop, sub, customer) != nil {
			return unconfirmed()
		}
	case "applied":
		proof, err := o.CustomerEvidence(ctx, shop, sub, customer, slot.ID, "")
		if err != nil || proof == nil || proof.Status != "supported" || proof.EvidenceID != result.EvidenceID || result.EvidenceID == patch.ExpectedID || proof.Value != patch.Value {
			return unconfirmed()
		}
	default:
		return unconfirmed()
	}
	if record(result.Status) != nil {
		return nil, memorusclient.ErrUnavailable
	}
	return result, nil
}
