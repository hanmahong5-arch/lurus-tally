package ai_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	appai "github.com/hanmahong5-arch/lurus-tally/internal/app/ai"
	"github.com/hanmahong5-arch/lurus-tally/internal/domain/team"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient/memorustest"
)

func correctionBody(b *shopBuyer, patch memorusclient.Correction) string {
	data, _ := json.Marshal(map[string]string{"customer_id": b.customer.String(), "expected_shop_id": b.shop.String(), "attribute": "payment_method", "expected_evidence_id": patch.ExpectedID, "expected_value": patch.ExpectedValue, "value": patch.Value, "confirm": "correct_current"})
	return string(data)
}

type correctionMemory struct {
	*memorusclient.Client
	writes, reads int
	result        *memorusclient.CorrectionResult
	proof         *memorusclient.SlotProof
}

func (m *correctionMemory) CorrectSlot(context.Context, string, string, string, memorusclient.Correction) (*memorusclient.CorrectionResult, error) {
	m.writes++
	if m.result == nil {
		return nil, context.DeadlineExceeded
	}
	return m.result, nil
}
func (m *correctionMemory) SlotEvidence(context.Context, string, string, string) (*memorusclient.SlotProof, error) {
	m.reads++
	return m.proof, nil
}

func TestCorrectionGuards(t *testing.T) {
	b := &shopBuyer{shop: uuid.New(), customer: uuid.New()}
	patch := memorusclient.Correction{ExpectedID: uuid.NewString(), ExpectedValue: "old", Value: "new"}
	body := correctionBody(b, patch)
	m := &correctionMemory{}
	audit := &forgetAudit{}
	o := appai.NewOrchestrator(nil, nil, nil, "").WithCustomerResolver(b).WithMemory(m).WithAudit(audit)
	request := func(payload string, status int) {
		t.Helper()
		reviewRoute(t, o, b.shop, "owner", team.RoleOwner, payload, status, "correct")
	}
	request(body, 503)
	o.WithCustomerCorrect()
	request(body, 503)
	o.WithCustomerReview(func(context.Context, uuid.UUID, string) (bool, error) { return false, nil })
	request(body, 403)
	o.WithCustomerReview(func(context.Context, uuid.UUID, string) (bool, error) { return true, nil })
	reviewRoute(t, o, b.shop, "", team.RoleOwner, body, 401, "correct")
	reviewRoute(t, o, b.shop, "manager", team.RoleManager, body, 403, "correct")
	reviewRoute(t, o, uuid.New(), "owner", team.RoleOwner, body, 403, "correct")
	request(strings.Replace(body, b.customer.String(), uuid.NewString(), 1), 404)
	for _, payload := range []string{
		strings.Replace(body, "correct_current", "confirm", 1),
		strings.Replace(body, "payment_method", "taste", 1),
		strings.Replace(body, patch.ExpectedID, uuid.Nil.String(), 1),
		strings.Replace(body, "new", "old", 1),
		strings.Replace(body, "new", " bad", 1),
		body[:len(body)-1] + `,"value":"duplicate"}`,
		body[:len(body)-1] + `,"user_id":"other"}`,
		body + "{}",
	} {
		request(payload, 400)
	}
	if _, err := o.CorrectCustomerSlot(appai.WithCostHidden(context.Background()), b.shop, "owner", b.customer, "payment_method", patch); err == nil {
		t.Fatal("cost-hidden write")
	}
	if m.writes != 0 || len(audit.records) != 0 {
		t.Fatal("invalid request reached mutation")
	}
	audit.failAt = 1
	request(body, 503)
	if m.writes != 0 {
		t.Fatal("write without intent audit")
	}
}

func TestCorrectionMustConfirm(t *testing.T) {
	b := &shopBuyer{shop: uuid.New(), customer: uuid.New()}
	patch := memorusclient.Correction{ExpectedID: uuid.NewString(), ExpectedValue: "private old", Value: "private new"}
	id := uuid.NewString()
	for _, scenario := range []string{"ok", "lost", "deniedAfterWrite", "deniedAfterRead", "differentValue", "differentID", "gone", "auditLost"} {
		t.Run(scenario, func(t *testing.T) {
			m := &correctionMemory{result: &memorusclient.CorrectionResult{Status: "applied", EvidenceID: id}, proof: &memorusclient.SlotProof{Status: "supported", Value: patch.Value, EvidenceID: id}}
			audit := &forgetAudit{}
			want, denyAt, checks := 503, 0, 0
			switch scenario {
			case "ok":
				want = 200
			case "lost":
				m.result = nil
			case "deniedAfterWrite":
				denyAt = 2
			case "deniedAfterRead":
				denyAt = 3
			case "differentValue":
				m.proof.Value = "private unexpected"
			case "differentID":
				m.proof.EvidenceID = uuid.NewString()
			case "gone":
				m.proof = &memorusclient.SlotProof{Status: "missing"}
			case "auditLost":
				audit.failAt = 2
			}
			o := appai.NewOrchestrator(nil, nil, nil, "").WithCustomerResolver(b).WithMemory(m).WithAudit(audit).WithCustomerCorrect().WithCustomerReview(func(context.Context, uuid.UUID, string) (bool, error) {
				checks++
				return checks != denyAt, nil
			})
			result := reviewRoute(t, o, b.shop, "owner", team.RoleOwner, correctionBody(b, patch), want, "correct")
			if want == 200 && (len(result) != 2 || result["status"] != "applied" || result["evidence_id"] != id || m.reads != 1 || checks != 3) {
				t.Fatal("not freshly verified")
			}
			if m.writes != 1 || len(audit.records) != 2 || audit.records[0].Payload["request_id"] != audit.records[1].Payload["request_id"] {
				t.Fatal("unexpected write or audit count")
			}
			if scenario == "deniedAfterWrite" && m.reads != 0 {
				t.Fatal("read after owner revocation")
			}
			data, _ := json.Marshal(audit.records)
			if strings.Contains(string(data), "private") || strings.Contains(string(data), id) || strings.Contains(string(data), patch.ExpectedID) {
				t.Fatal("sensitive details logged")
			}
		})
	}
}

func TestCustomerCorrectionLive(t *testing.T) {
	key := rand.Text()
	start := memorustest.Starter(t, key)
	base, stop := start("correction", "")
	defer stop()
	c, err := memorusclient.New(memorusclient.Config{BaseURL: base, APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	b := &shopBuyer{shop: uuid.New(), customer: uuid.New()}
	actor := uuid.NewString()
	o := appai.NewOrchestrator(nil, nil, nil, "").WithCustomerResolver(b).WithMemory(c).WithAudit(&forgetAudit{}).WithCustomerCorrect().WithCustomerReview(func(_ context.Context, shop uuid.UUID, sub string) (bool, error) {
		return shop == b.shop && sub == actor, nil
	})
	restart := func(run string) {
		t.Helper()
		stop()
		base, stop = start(run, "")
		c, err = memorusclient.New(memorusclient.Config{BaseURL: base, APIKey: key})
		if err != nil {
			t.Fatal(err)
		}
		o.WithMemory(c)
	}
	subject := appai.CustomerSubject(b.customer)
	initial, err := c.AddWithOptions(context.Background(), b.shop.String(), "月结30天", map[string]any{"source": "tally-ai", "tally_tenant_id": b.shop.String(), "subject_id": subject, "slot": "payment_method", "slot_single": true, "slot_value": "月结30天"}, memorusclient.AddOptions{})
	if err != nil {
		t.Fatal(err)
	}
	run := func(patch memorusclient.Correction) map[string]string {
		t.Helper()
		return reviewRoute(t, o, b.shop, actor, team.RoleOwner, correctionBody(b, patch), 200, "correct")
	}
	changed := func(patch memorusclient.Correction) {
		t.Helper()
		if out := run(patch); len(out) != 1 || out["status"] != "changed" {
			t.Fatal("stale correction accepted or leaked data")
		}
	}
	patch := memorusclient.Correction{ExpectedID: initial.ID, ExpectedValue: "月结30天", Value: "月结60天"}
	bad := patch
	bad.ExpectedValue = "cash"
	changed(bad)
	out := run(patch)
	if len(out) != 2 || out["status"] != "applied" || out["evidence_id"] == initial.ID || out["evidence_id"] == "" {
		t.Fatal("invalid correction receipt")
	}
	restart("after-write")
	changed(patch)
	proof := reviewRequest(t, o, b.shop, actor, team.RoleOwner, evidenceBody(b.shop, b.customer), 200)
	if proof["value"] != patch.Value || proof["evidence_id"] != out["evidence_id"] {
		t.Fatal("incorrect value after correction")
	}
	// Default search can still return historical matches. Exercise the real
	// prompt builder with a query that does not itself contain either answer.
	const query = "这位客户的付款方式是什么？"
	prompt := func() string {
		return appai.AugmentWithCustomerMemory(c, context.Background(), b.shop.String(), query,
			&appai.CustomerRef{ID: b.customer, Name: "测试客户"})
	}
	if got := prompt(); strings.Contains(got, patch.ExpectedValue) || strings.Count(got, patch.Value) != 1 {
		t.Fatal("corrected fact missing, duplicated or mixed with previous value in prompt")
	}
	erased, err := c.ForgetSlot(context.Background(), b.shop.String(), subject, "payment_method")
	if err != nil || erased.Erased != 2 {
		t.Fatal("did not erase both versions", err)
	}
	restart("after-forget")
	if prompt() != query {
		t.Fatal("erased fact still augmented the customer prompt")
	}
	changed(memorusclient.Correction{ExpectedID: out["evidence_id"], ExpectedValue: patch.Value, Value: "cash"})
	if got := reviewRequest(t, o, b.shop, actor, team.RoleOwner, evidenceBody(b.shop, b.customer), 200); got["status"] != "missing" {
		t.Fatal("stale write resurrected erased slot")
	}
}
