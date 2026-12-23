package services

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/mail"
	"strings"

	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

func (s *UserService) registrationChallenges() (repository.CustomerRegistrationChallengeRepository, error) {
	if s == nil || s.hasher == nil {
		return nil, errors.New("registration verification unavailable")
	}
	store, ok := s.registrationRepo.(repository.CustomerRegistrationChallengeRepository)
	if !ok {
		return nil, errors.New("registration verification unavailable")
	}
	return store, nil
}

func normalizedRegistrationEmail(email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || len(email) > 320 {
		return "", errors.New("invalid email")
	}
	return email, nil
}

// StartCustomerRegistration responds identically for existing and new
// mailboxes. Neither path creates an account until a 15-minute code is proved.
func (s *UserService) StartCustomerRegistration(ctx context.Context, name, email, password string) error {
	store, err := s.registrationChallenges()
	if err != nil {
		return err
	}
	email, err = normalizedRegistrationEmail(email)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if len(name) < 2 || len(name) > 255 || len(password) < 6 || len(password) > 1024 {
		return errors.New("invalid registration details")
	}
	passwordHash, err := s.hasher.HashPassword(password)
	if err != nil {
		return err
	}
	_, err = store.StartCustomerRegistration(ctx, email, name, passwordHash)
	return err
}

// CompleteCustomerRegistration returns nil when the verified mailbox already
// owns an account. The caller may show a sign-in link; no reset is performed.
func (s *UserService) CompleteCustomerRegistration(ctx context.Context, email, code string) (*entities.User, error) {
	store, err := s.registrationChallenges()
	if err != nil {
		return nil, err
	}
	email, err = normalizedRegistrationEmail(email)
	if err != nil || len(code) != 43 {
		return nil, repository.ErrRegistrationChallengeInvalid
	}
	digest := sha256.Sum256([]byte(code))
	return store.CompleteCustomerRegistration(ctx, email, digest[:])
}
