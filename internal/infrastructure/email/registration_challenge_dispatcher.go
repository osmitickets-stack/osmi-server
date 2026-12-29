package email

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type RegistrationChallengeSender interface {
	SendCustomerRegistrationChallenge(recipient, code string, attemptID uuid.UUID) (string, error)
}

type RegistrationChallengeDispatcher struct {
	pool   *pgxpool.Pool
	sender RegistrationChallengeSender
}

func NewRegistrationChallengeDispatcher(pool *pgxpool.Pool, sender RegistrationChallengeSender) *RegistrationChallengeDispatcher {
	return &RegistrationChallengeDispatcher{pool: pool, sender: sender}
}

func (d *RegistrationChallengeDispatcher) HoldExpiredLeases(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return errors.New("registration dispatcher unavailable")
	}
	_, err := d.pool.Exec(ctx, `UPDATE auth.customer_registration_challenges
		SET delivery_status='pending',lease_until=NULL,next_attempt_at=now()
		WHERE delivery_status='preparing' AND lease_until<now() AND expires_at>now()`)
	if err != nil {
		return err
	}
	_, err = d.pool.Exec(ctx, `WITH expired AS (
		UPDATE auth.customer_registration_challenges
		SET delivery_status='acceptance_unknown',lease_until=NULL
		WHERE delivery_status='sending' AND lease_until<now()
		RETURNING attempt_id
	) UPDATE auth.customer_registration_send_attempts a
		SET status='acceptance_unknown'
		FROM expired WHERE a.id=expired.attempt_id AND a.status='sending'`)
	return err
}

func (d *RegistrationChallengeDispatcher) ProcessOne(ctx context.Context) (bool, error) {
	if d == nil || d.pool == nil || d.sender == nil {
		return false, errors.New("registration dispatcher unavailable")
	}
	email, err := d.claim(ctx)
	if err != nil || email == "" {
		return false, err
	}
	suppressed, err := NewTicketEmailOutbox(d.pool).IsSuppressed(ctx, email)
	if err != nil {
		return true, err
	} // preparation lease is safe to retry
	if suppressed {
		_, err = d.pool.Exec(ctx, `UPDATE auth.customer_registration_challenges
			SET delivery_status='rejected',lease_until=NULL WHERE email=$1 AND delivery_status='preparing'`, email)
		return true, err
	}
	code, digest, err := newEmailChallenge()
	if err != nil {
		return true, err
	}
	attempt := uuid.New()
	started, err := d.beginSend(ctx, email, digest[:], attempt)
	if err != nil || !started {
		return true, err
	}
	messageID, sendErr := d.sender.SendCustomerRegistrationChallenge(email, code, attempt)
	state := "accepted"
	if sendErr != nil || messageID == "" {
		state = "acceptance_unknown"
		messageID = ""
	}
	// The uncertain send window is never automatically retried. A new code
	// requires another explicit, rate-limited request from the buyer.
	if err = d.recordResult(ctx, attempt, state, messageID); err != nil {
		return true, err
	}
	return true, nil
}

func newEmailChallenge() (string, [32]byte, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", [32]byte{}, err
	}
	code := base64.RawURLEncoding.EncodeToString(secret[:])
	return code, sha256.Sum256([]byte(code)), nil
}

func (d *RegistrationChallengeDispatcher) claim(ctx context.Context) (string, error) {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var email string
	err = tx.QueryRow(ctx, `SELECT email::text FROM auth.customer_registration_challenges
		WHERE delivery_status='pending' AND next_attempt_at<=now() AND expires_at>now()
		ORDER BY next_attempt_at,email LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(&email)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `UPDATE auth.customer_registration_challenges
		SET delivery_status='preparing',lease_until=now()+interval '2 minutes' WHERE email=$1`, email)
	if err != nil {
		return "", err
	}
	return email, tx.Commit(ctx)
}

func (d *RegistrationChallengeDispatcher) beginSend(ctx context.Context, email string, codeHash []byte, attempt uuid.UUID) (bool, error) {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE auth.customer_registration_challenges
		SET delivery_status='sending',challenge_hash=$2,attempt_id=$3,
		lease_until=now()+interval '2 minutes'
		WHERE email=$1 AND delivery_status='preparing' AND lease_until>now() AND expires_at>now()`, email, codeHash, attempt)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() != 1 {
		return false, nil
	}
	_, err = tx.Exec(ctx, `INSERT INTO auth.customer_registration_send_attempts(id,recipient_sha256,status)
		VALUES($1,$2,'sending')`, attempt, recipientHash(email))
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (d *RegistrationChallengeDispatcher) recordResult(ctx context.Context, attempt uuid.UUID, state, messageID string) error {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `UPDATE auth.customer_registration_send_attempts SET
		status=CASE WHEN status='sending' THEN $2 ELSE status END,
		provider_message_id=COALESCE(provider_message_id,NULLIF($3,'')) WHERE id=$1`, attempt, state, messageID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE auth.customer_registration_challenges SET
		delivery_status=$2,provider_message_id=NULLIF($3,''),lease_until=NULL
		WHERE attempt_id=$1 AND delivery_status='sending'`, attempt, state, messageID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
