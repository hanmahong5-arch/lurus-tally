package memorusclient

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestHandoffLive exercises a real SQLite server and real keys generated only
// for this test. The recipient and its peer deliberately share a tenant.
func TestHandoffLive(t *testing.T) {
	start := newLiveServerStarter(t, rand.Text())
	senderKey, tallyKey, peerKey := rand.Text(), rand.Text(), rand.Text()
	var sender, tally, peer *Client
	launch := func(stage, recipients string) func() {
		t.Helper()
		cfg := fmt.Sprintf(`
[[memory.evidence_routes]]
name="payment_method"
kinds=["partner"]
slots=["payment_method"]
query="^how does this customer pay$"
handoff=true
handoff_recipients={ %[4]s }

[memory.tenancy]
enabled=true
[memory.tenancy.keys]
"%[1]s"="demo"
"%[2]s"="demo"
"%[3]s"="demo"
[memory.provenance]
bind_source_to_key=true
[memory.provenance.key_sources]
"%[1]s"="sender"
"%[2]s"="tally"
"%[3]s"="peer"
`, senderKey, tallyKey, peerKey, recipients)
		client, stop := start(stage, cfg)
		sender, tally, peer = client(senderKey), client(tallyKey), client(peerKey)
		return stop
	}
	const route = "payment_method"
	shop, customer := uuid.NewString(), "partner:"+uuid.NewString()
	ctx := context.Background()
	write := func(value string, age time.Duration) string {
		t.Helper()
		since := time.Now().UTC().Add(-age)
		result, err := sender.AddWithOptions(ctx, shop, "Customer pays by "+value, map[string]any{
			"subject_id": customer, "slot": route, "slot_single": true, "slot_value": value,
			"tally_tenant_id": shop,
		}, AddOptions{ValidFrom: &since})
		if err != nil || result == nil || result.ID == "" {
			t.Fatal("could not write typed customer fact")
		}
		return result.ID
	}
	issue := func(recipient, id string) string {
		t.Helper()
		rev, err := sender.IssueHandoff(ctx, shop, customer, route, recipient, []string{id})
		if err != nil || rev == "" {
			t.Fatalf("issue for %s failed: %v", recipient, err)
		}
		return rev
	}
	supported := func(c *Client, rev, id, value string) {
		t.Helper()
		result, err := c.VerifyHandoff(ctx, shop, customer, route, rev)
		if err != nil || result == nil || result.Value != value || len(result.EvidenceIDs) != 1 || result.EvidenceIDs[0] != id {
			t.Fatalf("expected exact current proof: %v", err)
		}
	}
	stale := func(c *Client, user, subject, rev string) {
		t.Helper()
		result, err := c.VerifyHandoff(ctx, user, subject, route, rev)
		if result != nil || !errors.Is(err, ErrStaleHandoff) {
			t.Fatalf("expected stale with no answer: %v", err)
		}
	}

	stop := launch("initial", "tally=1, peer=1")
	first := write("cash", 2*time.Hour)
	old := issue("tally", first)
	supported(tally, old, first, "cash")
	stale(peer, shop, customer, old)
	stale(tally, uuid.NewString(), customer, old)
	stale(tally, shop, "partner:"+uuid.NewString(), old)
	second := write("transfer", time.Hour)
	stale(tally, shop, customer, old)
	current, other := issue("tally", second), issue("peer", second)
	supported(tally, current, second, "transfer")
	supported(peer, other, second, "transfer")
	stop()

	stop = launch("rotate", "tally=2, peer=1")
	stale(tally, shop, customer, current)
	supported(peer, other, second, "transfer")
	fresh := issue("tally", second)
	supported(tally, fresh, second, "transfer")
	stop()

	stop = launch("revoke", "peer=1")
	stale(tally, shop, customer, fresh)
	if rev, err := sender.IssueHandoff(ctx, shop, customer, route, "tally", []string{second}); rev != "" || !errors.Is(err, ErrStaleHandoff) {
		t.Fatalf("revoked recipient received a new handoff: %v", err)
	}
	supported(peer, other, second, "transfer")
	if err := sender.Delete(ctx, second); err != nil {
		t.Fatal(err)
	}
	stale(peer, shop, customer, other)
	stop()

	launch("deleted", "peer=1")
	stale(peer, shop, customer, other)
}
