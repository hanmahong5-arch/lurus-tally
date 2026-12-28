package team

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	domain "github.com/hanmahong5-arch/lurus-tally/internal/domain/team"
)

func TestCurrentOwnerIgnoresCachedGrant(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if role, err := e.svc.ResolveRole(ctx, e.tenant, "owner"); err != nil || role != domain.RoleOwner {
		t.Fatal(role, err)
	}
	check := func(want, fail bool) {
		t.Helper()
		got, err := e.svc.CurrentOwner(ctx, e.tenant, "owner")
		if got != want || (err != nil) != fail {
			t.Fatalf("owner=%v error=%v", got, err)
		}
	}
	check(true, false)
	e.org.members[1].Role = "member"
	check(false, false)
	delete(e.org.members, 1)
	check(false, false)
	e.org.getErr = errors.New("unavailable")
	check(false, true)
	e.org.getErr = nil
	e.store.maps["owner"].AccountID = 0
	check(false, true)
	e.store.orgID = 0
	check(true, false)
	if ok, _ := e.svc.CurrentOwner(ctx, uuid.New(), "owner"); ok {
		t.Fatal("foreign owner")
	}
}
