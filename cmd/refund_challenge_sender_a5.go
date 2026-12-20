//go:build a5_isolated_stripe

package main

import (
	"context"
	"errors"
	"os"

	"github.com/google/uuid"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
)

type isolatedChallengeCapture struct{}

func (isolatedChallengeCapture) SendRefundGuestChallenge(_ string, code string, _ uuid.UUID) (string, error) {
	path := os.Getenv("OSMI_A5_CHALLENGE_CAPTURE")
	if path == "" {
		return "", errors.New("isolated challenge capture unavailable")
	}
	if err := os.WriteFile(path, []byte(code), 0600); err != nil {
		return "", err
	}
	return "ses-isolated-challenge", nil
}

func newRefundChallengeSender(_ context.Context) (services.RefundGuestChallengeSender, error) {
	return isolatedChallengeCapture{}, nil
}
