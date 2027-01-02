package services

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

var (
	ErrOrganizerApplicationName   = errors.New("organizer name must have 2 to 120 characters")
	ErrOrganizerApplicationReview = errors.New("explicit identity verification is required to approve")
)

func (s *OrganizerService) Apply(ctx context.Context, userID int64, name string) (*entities.Organizer, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 2 || n > 120 || strings.ContainsFunc(name, unicode.IsControl) {
		return nil, ErrOrganizerApplicationName
	}
	o := &entities.Organizer{Name: name, Slug: "organizador-" + uuid.NewString(), UserID: &userID}
	if err := s.organizerRepo.CreateApplication(ctx, o); err != nil {
		return nil, err
	}
	return o, nil
}

func (s *OrganizerService) MyApplication(ctx context.Context, userID int64) (*entities.Organizer, error) {
	return s.organizerRepo.FindLatestApplication(ctx, userID)
}

func (s *OrganizerService) PendingApplications(ctx context.Context) ([]*entities.Organizer, error) {
	return s.organizerRepo.ListPendingApplications(ctx)
}

func (s *OrganizerService) Review(ctx context.Context, publicID string, reviewerID int64, decision string, identityVerified bool) (*entities.Organizer, error) {
	if _, err := uuid.Parse(publicID); err != nil {
		return nil, ErrOrganizerPublicIDRequired
	}
	if (decision != "approved" && decision != "rejected") || (decision == "approved") != identityVerified {
		return nil, ErrOrganizerApplicationReview
	}
	return s.organizerRepo.ReviewApplication(ctx, publicID, reviewerID, identityVerified)
}

func (s *BuyerAuthorizationService) OrganizerApplicationActor(ctx context.Context, admin bool) (int64, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return 0, err
	}
	if admin && !user.IsSuperuser {
		return 0, ErrBuyerAccessDenied
	}
	if !admin && !user.EmailVerified {
		return 0, repository.ErrOrganizerApplicantUnavailable
	}
	return user.ID, nil
}
