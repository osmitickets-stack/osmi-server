package services

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	osmicontext "github.com/osmitickets-stack/osmi-server/internal/context"
	"google.golang.org/grpc/metadata"
)

const checkoutPilotSlot = "checkout_pilot_slot"
const checkoutAdmissionMetadata = "osmi-checkout-admission"

var (
	ErrCheckoutPilotClosed = errors.New("checkout is closed")
	ErrCheckoutPilotDenied = errors.New("checkout admission is not valid")
	ErrCheckoutPilotScope  = errors.New("order is outside the authorized checkout window")
)

type checkoutPilotParticipant struct {
	AdmissionSHA256 string `json:"admission_sha256"`
	UserID          string `json:"user_id"`
	Email           string `json:"email"`
}

type checkoutPilotConfig struct {
	ID           string                     `json:"id"`
	StartsAt     time.Time                  `json:"starts_at"`
	EndsAt       time.Time                  `json:"ends_at"`
	EventID      string                     `json:"event_id"`
	TicketTypeID string                     `json:"ticket_type_id"`
	Quantity     int                        `json:"quantity"`
	AmountMinor  int64                      `json:"amount_minor"`
	Participants []checkoutPilotParticipant `json:"participants"`
}

// CheckoutPilot is nil for the existing checkout behavior. A non-nil pilot
// without a policy fails closed while confirmation and webhooks remain available.
type CheckoutPilot struct {
	policy       *checkoutPilotConfig
	participants map[[32]byte]checkoutPilotParticipant
}

func LoadCheckoutPilot(mode, path string) (*CheckoutPilot, error) {
	if mode == "" && path == "" {
		return nil, nil
	}
	closed := &CheckoutPilot{}
	if mode == "closed" && path == "" {
		return closed, nil
	}
	if mode != "active" || path == "" {
		return closed, fmt.Errorf("invalid checkout pilot configuration")
	}
	f, err := os.Open(path)
	if err != nil {
		return closed, fmt.Errorf("checkout pilot policy cannot be read")
	}
	defer f.Close()
	const maxPolicy = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(f, maxPolicy+1))
	if err != nil || len(raw) > maxPolicy {
		return closed, fmt.Errorf("invalid checkout pilot policy")
	}
	var cfg checkoutPilotConfig
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&cfg) != nil || decoder.Decode(new(any)) != io.EOF {
		return closed, fmt.Errorf("invalid checkout pilot policy")
	}
	if !canonicalPilotUUID(cfg.ID) || !canonicalPilotUUID(cfg.EventID) || !canonicalPilotUUID(cfg.TicketTypeID) ||
		cfg.StartsAt.IsZero() || !cfg.EndsAt.After(cfg.StartsAt) || cfg.Quantity < 1 || cfg.Quantity > 20 ||
		cfg.AmountMinor < 1 || len(cfg.Participants) == 0 {
		return closed, fmt.Errorf("invalid checkout pilot scope")
	}
	participants := make(map[[32]byte]checkoutPilotParticipant, len(cfg.Participants))
	emails := make(map[string]bool, len(cfg.Participants))
	users := make(map[string]bool, len(cfg.Participants))
	for _, participant := range cfg.Participants {
		b, err := hex.DecodeString(participant.AdmissionSHA256)
		participant.Email = strings.ToLower(strings.TrimSpace(participant.Email))
		email, mailErr := mail.ParseAddress(participant.Email)
		if err != nil || len(b) != 32 || mailErr != nil || email.Address != participant.Email ||
			emails[participant.Email] || participant.UserID != "" &&
			(!canonicalPilotUUID(participant.UserID) || users[participant.UserID]) {
			return closed, fmt.Errorf("invalid or repeated checkout participant")
		}
		digest := [32]byte(b)
		if _, exists := participants[digest]; exists {
			return closed, fmt.Errorf("repeated checkout admission")
		}
		participants[digest] = participant
		emails[participant.Email] = true
		users[participant.UserID] = true
	}
	return &CheckoutPilot{policy: &cfg, participants: participants}, nil
}

func canonicalPilotUUID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && id.String() == value
}

func (p *CheckoutPilot) available(now time.Time) error {
	if p != nil && (p.policy == nil || now.Before(p.policy.StartsAt) || !now.Before(p.policy.EndsAt)) {
		return ErrCheckoutPilotClosed
	}
	return nil
}

func (p *CheckoutPilot) admit(ctx context.Context, email string) (string, error) {
	if err := p.available(time.Now()); err != nil || p == nil {
		return "", err
	}
	md, _ := metadata.FromIncomingContext(ctx)
	keys := md.Get(checkoutAdmissionMetadata)
	if len(keys) != 1 || len(keys[0]) != 43 {
		return "", ErrCheckoutPilotDenied
	}
	grant, err := base64.RawURLEncoding.Strict().DecodeString(keys[0])
	if err != nil || len(grant) != 32 {
		return "", ErrCheckoutPilotDenied
	}
	participant, exists := p.participants[sha256.Sum256(grant)]
	userID, _ := osmicontext.GetUserID(ctx)
	if !exists || userID != participant.UserID || !strings.EqualFold(strings.TrimSpace(email), participant.Email) {
		return "", ErrCheckoutPilotDenied
	}
	// The slot is stable when the same participant's admission is rotated.
	actor := "guest:" + participant.Email
	if userID != "" {
		actor = "account:" + userID
	}
	digest := sha256.Sum256([]byte(p.policy.ID + ":" + actor))
	return hex.EncodeToString(digest[:]), nil
}

func (p *CheckoutPilot) reserveSlot(ctx context.Context, tx pgx.Tx, slot, attempt string) error {
	if slot == "" {
		return nil
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "osmi-pilot:"+slot); err != nil {
		return fmt.Errorf("lock authorized checkout: %w", err)
	}
	if err := p.available(time.Now()); err != nil {
		return err
	}
	var used bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT FROM billing.orders
		WHERE metadata->>'checkout_pilot_slot'=$1
		  AND metadata->>'checkout_attempt_id' IS DISTINCT FROM $2)`, slot, attempt).Scan(&used); err != nil {
		return fmt.Errorf("check authorized checkout: %w", err)
	}
	if used {
		return ErrCheckoutPilotScope
	}
	return nil
}

func (p *CheckoutPilot) verifyStoredScope(ctx context.Context, tx pgx.Tx, id int64, storedSlot any, slot string) error {
	if slot == "" {
		if storedSlot != nil {
			return ErrCheckoutPilotClosed
		}
		return nil
	}
	if storedSlot != slot {
		return ErrCheckoutPilotDenied
	}
	var withinScope bool
	err := tx.QueryRow(ctx, `SELECT
		o.currency='MXN' AND round(o.total_amount*100)::bigint=$2
		AND (SELECT count(*) FROM billing.order_items WHERE order_id=o.id)=1
		AND EXISTS (
			SELECT FROM billing.order_items i JOIN ticketing.ticket_types tt ON tt.id=i.ticket_type_id
			JOIN ticketing.events e ON e.id=tt.event_id
			WHERE i.order_id=o.id AND i.quantity=$3 AND tt.public_uuid=$4 AND e.public_uuid=$5
		)
		AND (SELECT count(*) FROM ticketing.tickets WHERE order_id=o.id)=$3
		AND NOT EXISTS (
			SELECT FROM ticketing.tickets t JOIN ticketing.ticket_types tt ON tt.id=t.ticket_type_id
			JOIN ticketing.events e ON e.id=t.event_id
			WHERE t.order_id=o.id AND (tt.public_uuid<>$4 OR e.public_uuid<>$5)
		)
		FROM billing.orders o WHERE o.id=$1`,
		id, p.policy.AmountMinor, p.policy.Quantity, p.policy.TicketTypeID, p.policy.EventID).Scan(&withinScope)
	if err != nil {
		return fmt.Errorf("check persisted checkout scope: %w", err)
	}
	if !withinScope {
		return ErrCheckoutPilotScope
	}
	return p.available(time.Now())
}

func (s *OrderService) SetCheckoutPilot(pilot *CheckoutPilot)   { s.checkoutPilot = pilot }
func (s *PaymentService) SetCheckoutPilot(pilot *CheckoutPilot) { s.checkoutPilot = pilot }
