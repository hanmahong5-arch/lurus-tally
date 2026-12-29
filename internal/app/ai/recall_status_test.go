package ai

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
)

type recallProbe struct {
	objectMemory
	initial, filtered error
}

func (p *recallProbe) Search(context.Context, string, string, int) ([]memorusclient.Memory, error) {
	return p.similar, p.initial
}
func (p *recallProbe) SearchWithFilter(context.Context, string, string, int, map[string]string) ([]memorusclient.Memory, error) {
	return p.own, p.filtered
}

func TestRecallStatus(t *testing.T) {
	customer := &CustomerRef{ID: zhangID, Name: "Zhang"}
	for _, tc := range []struct {
		name              string
		initial, filtered error
		customer          *CustomerRef
		view              *memorusclient.ObjectView
		status            RecallStatus
		count             int
	}{
		{"empty", nil, nil, nil, nil, RecallEmpty, 0},
		{"transport", memorusclient.ErrUnavailable, nil, nil, nil, RecallUnavailable, 0},
		{"deadline", fmt.Errorf("lookup: %w", context.DeadlineExceeded), nil, nil, nil, RecallTimeout, 0},
		{"partial", memorusclient.ErrPartialRecall, nil, nil, nil, RecallPartial, 0},
		{"no view", nil, nil, customer, nil, RecallPartial, 0},
		{"truncated", nil, nil, customer, &memorusclient.ObjectView{SubjectID: CustomerSubject(zhangID), Truncated: true}, RecallPartial, 0},
		{"wrong subject", nil, nil, customer, &memorusclient.ObjectView{SubjectID: CustomerSubject(liID)}, RecallPartial, 0},
		{"verified empty", nil, nil, customer, &memorusclient.ObjectView{SubjectID: CustomerSubject(zhangID)}, RecallEmpty, 0},
		{"filtered timeout", nil, context.DeadlineExceeded, customer, zhangView(), RecallPartial, 3},
		{"all sources", nil, nil, customer, zhangView(), RecallUsed, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &recallProbe{initial: tc.initial, filtered: tc.filtered}
			p.view = tc.view
			if p.initial != nil {
				p.similar = []memorusclient.Memory{hit("poison", "discard me", 1, "", false)}
			}
			if p.filtered != nil {
				p.own = []memorusclient.Memory{hit("poison", "discard me", 1, CustomerSubject(zhangID), false)}
			}
			out, n, status := recallMemories(p, context.Background(), "shop", "query", tc.customer)
			if n != tc.count || status != tc.status || strings.Contains(out, "discard me") || (n == 0 && out != "query") {
				t.Fatalf("count=%d status=%s output=%s", n, status, out)
			}
			policy := (&Orchestrator{memory: p}).withMemoryPolicy(buildMessages(ChatInput{}), status)[0].Content.(string)
			degraded := tc.status == RecallPartial || tc.status == RecallTimeout || tc.status == RecallUnavailable
			if strings.Contains(policy, "Memory lookup was incomplete") != degraded {
				t.Fatal("incorrect prompt guidance")
			}
		})
	}
	for _, mc := range []MemoryClient{nil, &recallProbe{}} {
		if out, n, status := recallMemories(mc, context.Background(), "", "query", nil); out != "query" || n != 0 || status != RecallDisabled {
			t.Fatalf("disabled: %q %d %s", out, n, status)
		}
	}
}
