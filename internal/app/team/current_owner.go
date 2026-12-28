package team

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	domain "github.com/hanmahong5-arch/lurus-tally/internal/domain/team"
)

// CurrentOwner deliberately bypasses role caching and last-known projections.
// For a linked shop only a current platform membership is authoritative.
func (s *Service) CurrentOwner(ctx context.Context, shop uuid.UUID, sub string) (bool, error) {
	if shop == uuid.Nil || strings.TrimSpace(sub) == "" {
		return false, nil
	}
	mapping, err := s.store.MappingBySub(ctx, sub)
	if err != nil {
		return false, err
	}
	if mapping == nil || mapping.TenantID != shop || mapping.IDPSubject != sub {
		return false, nil
	}
	_, orgID, err := s.store.TenantOrg(ctx, shop)
	if err != nil {
		return false, err
	}
	if orgID == 0 {
		return domain.NormalizeLegacy(mapping.Role, mapping.IsOwner) == domain.RoleOwner, nil
	}
	if s.org == nil {
		return false, errors.New("current shop membership unavailable")
	}
	account := mapping.AccountID
	// This read must not provision accounts for an incomplete mapping.
	if account <= 0 {
		return false, ErrUnavailable
	}
	member, err := s.org.GetMember(ctx, orgID, account)
	if errors.Is(err, ErrNotMember) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return member != nil && member.AccountID == account && domain.FromPlatform(member.Role, member.ProductRoles) == domain.RoleOwner, nil
}
