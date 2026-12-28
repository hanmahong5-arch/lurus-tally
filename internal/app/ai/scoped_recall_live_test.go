package ai

import (
	"context"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient"
	"github.com/hanmahong5-arch/lurus-tally/internal/pkg/memorusclient/memorustest"
)

// Both shops deliberately share a Memorus key and the same partner UUID.
// Assert against the final prompt so neither search path can undo object scope.
func TestScopedCustomerRecallLive(t *testing.T) {
	t.Run("POST", func(t *testing.T) { checkShopRecall(t, true) })
	t.Run("GET", func(t *testing.T) { checkShopRecall(t, false) })
}

func checkShopRecall(t *testing.T, jsonSearch bool) {
	key := rand.Text()
	base, stop := memorustest.Starter(t, key)("recall", "")
	defer stop()
	client, err := memorusclient.New(memorusclient.Config{BaseURL: base, APIKey: key, JSONSearch: jsonSearch})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a, b := uuid.NewString(), uuid.NewString()
	customer := &CustomerRef{ID: uuid.New(), Name: "Dana"}
	subject := CustomerSubject(customer.ID)
	const query = "TALLYRECALL60"
	write := func(shop, value string, age time.Duration) string {
		t.Helper()
		since := time.Now().UTC().Add(-age)
		result, err := client.AddWithOptions(ctx, shop, query+" pays by "+value, map[string]any{
			"subject_id": subject, "slot": "payment_method", "slot_single": true, "slot_value": value, "tally_tenant_id": shop,
		}, memorusclient.AddOptions{ValidFrom: &since})
		if err != nil || result == nil || result.ID == "" {
			t.Fatal("write failed", err)
		}
		return result.ID
	}
	const note = "requests paper receipts"
	if _, err := client.Add(ctx, a, query+" "+note, map[string]any{"subject_id": subject, "tally_tenant_id": a}); err != nil {
		t.Fatal(err)
	}
	check := func(shop string, want []string, absent ...string) {
		t.Helper()
		prompt := AugmentWithCustomerMemory(client, ctx, shop, query, customer)
		for _, v := range want {
			if strings.Count(prompt, v) != 1 {
				t.Errorf("expected exactly one %q in %q", v, prompt)
			}
		}
		for _, v := range absent {
			if strings.Contains(prompt, v) {
				t.Errorf("unexpected %q in %q", v, prompt)
			}
		}
	}
	first := write(a, "cash", 3*time.Hour)
	write(b, "voucher", 2*time.Hour)
	check(a, []string{"cash", note}, "voucher")
	check(b, []string{"voucher"}, "cash", note)
	latest := write(a, "transfer", time.Hour)
	check(a, []string{"transfer", note}, "cash", "voucher")
	check(b, []string{"voucher"}, "cash", "transfer", note)
	// Query the actual historical tool between shop B's write and A's correction.
	o, _ := factOrchestrator(t, []CustomerRef{*customer}, client)
	at := time.Now().UTC().Add(-90 * time.Minute).Format(time.RFC3339Nano)
	for shop, want := range map[string]string{a: "cash", b: "voucher"} {
		result, err := o.recallCustomerFactsAsOf(ctx, uuid.MustParse(shop), `{"customer":"Dana","as_of":"`+at+`"}`)
		if err != nil || !strings.Contains(result, want) || strings.Contains(result, "transfer") || strings.Contains(result, "voucher") != (shop == b) || strings.Contains(result, "cash") != (shop == a) {
			t.Errorf("historical tool: %v %s", err, result)
		}
	}
	if err := client.Delete(ctx, latest); err != nil {
		t.Fatal(err)
	}
	// Deleting a correction alone reopens its predecessor under the
	// Memorus timeline contract. Remove both rows to forget the slot.
	check(a, []string{"cash", note}, "transfer", "voucher")
	check(b, []string{"voucher"}, "cash", "transfer", note)
	if err := client.Delete(ctx, first); err != nil {
		t.Fatal(err)
	}
	check(a, []string{note}, "cash", "voucher", "transfer")
	check(b, []string{"voucher"}, "cash", "transfer", note)
}
