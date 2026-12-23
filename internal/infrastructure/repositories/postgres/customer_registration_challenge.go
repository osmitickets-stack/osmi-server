package postgres

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

// StartCustomerRegistration serializes requests for one address. Existing
// accounts deliberately take the same path; the public API reveals no result.
func (r *UserRepository) StartCustomerRegistration(ctx context.Context, email, name, passwordHash string) (bool, error) {
	if r == nil || r.db == nil {
		return false, repository.ErrRegistrationChallengeInvalid
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	// Bound retention without requiring a background job. This touches only
	// stale pending challenges and never an account or purchase.
	_, err = tx.Exec(ctx, `DELETE FROM auth.customer_registration_challenges WHERE email IN (
		SELECT email FROM auth.customer_registration_challenges
		WHERE expires_at < now() - interval '1 day' ORDER BY expires_at LIMIT 100)`)
	if err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, `DELETE FROM auth.customer_registration_send_attempts WHERE id IN (
		SELECT id FROM auth.customer_registration_send_attempts
		WHERE created_at < now() - interval '30 days' ORDER BY created_at LIMIT 100)`)
	if err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO auth.customer_registration_challenges
		(email,full_name,password_hash,expires_at)
		VALUES($1,$2,$3,now()+interval '15 minutes') ON CONFLICT(email) DO NOTHING`,
		email, name, passwordHash)
	if err != nil {
		return false, err
	}
	var windowStart, updatedAt time.Time
	var count int
	err = tx.QueryRow(ctx, `SELECT window_started_at,window_count,updated_at
		FROM auth.customer_registration_challenges WHERE email=$1 FOR UPDATE`, email).
		Scan(&windowStart, &count, &updatedAt)
	if err != nil {
		return false, err
	}
	now := time.Now().UTC()
	recipientHash := sha256.Sum256([]byte(email))
	var suppressed bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM notifications.email_suppressions
		WHERE recipient_sha256=$1)`, hex.EncodeToString(recipientHash[:])).Scan(&suppressed); err != nil {
		return false, err
	}
	if suppressed {
		return false, tx.Commit(ctx)
	}
	if now.Sub(windowStart) >= time.Hour {
		windowStart = now
		count = 0
	}
	if count >= 3 || (count > 0 && now.Sub(updatedAt) < time.Minute) {
		return false, tx.Commit(ctx)
	}
	_, err = tx.Exec(ctx, `UPDATE auth.customer_registration_challenges SET
		full_name=$2,password_hash=$3,challenge_hash=NULL,attempt_id=NULL,
		provider_message_id=NULL,delivery_status='pending',lease_until=NULL,next_attempt_at=now(),
		expires_at=now()+interval '15 minutes',attempts=0,
		window_started_at=$4,window_count=$5,updated_at=now()
		WHERE email=$1`, email, name, passwordHash, windowStart, count+1)
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// CompleteCustomerRegistration holds the challenge lock while creating both
// account rows. One code can create at most one buyer, including concurrent
// confirmations. Existing accounts remain untouched even after a valid code.
func (r *UserRepository) CompleteCustomerRegistration(ctx context.Context, email string, codeHash []byte) (*entities.User, error) {
	if r == nil || r.db == nil || len(codeHash) != sha256.Size {
		return nil, repository.ErrRegistrationChallengeInvalid
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var name, passwordHash string
	var storedHash []byte
	var expires time.Time
	var attempts int
	err = tx.QueryRow(ctx, `SELECT full_name,password_hash,challenge_hash,expires_at,attempts
		FROM auth.customer_registration_challenges WHERE email=$1 FOR UPDATE`, email).
		Scan(&name, &passwordHash, &storedHash, &expires, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, repository.ErrRegistrationChallengeInvalid
	}
	if err != nil {
		return nil, err
	}
	if attempts >= 5 || !time.Now().Before(expires) {
		return nil, repository.ErrRegistrationChallengeInvalid
	}
	if subtle.ConstantTimeCompare(storedHash, codeHash) != 1 {
		_, err = tx.Exec(ctx, `UPDATE auth.customer_registration_challenges SET attempts=attempts+1 WHERE email=$1`, email)
		if err != nil {
			return nil, err
		}
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
		return nil, repository.ErrRegistrationChallengeInvalid
	}
	var exists bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM auth.users WHERE lower(email::text)=$1)`, email).Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		if _, err = tx.Exec(ctx, `DELETE FROM auth.customer_registration_challenges WHERE email=$1`, email); err != nil {
			return nil, err
		}
		return nil, tx.Commit(ctx)
	}
	now := time.Now().UTC()
	username := "buyer-" + uuid.NewString()
	user := &entities.User{Email: email, Username: &username, PasswordHash: passwordHash,
		FirstName: &name, FullName: &name, EmailVerified: true, VerifiedAt: &now,
		IsActive: true, PreferredLanguage: "es", PreferredCurrency: "MXN", Timezone: "UTC",
		CreatedAt: now, UpdatedAt: now}
	user.SetRole("customer")
	if err = r.createWith(ctx, tx, user); err != nil {
		return nil, err
	}
	customer := &entities.Customer{PublicID: uuid.NewString(), UserID: &user.ID,
		FullName: name, Email: email, IsActive: true, CreatedAt: now, UpdatedAt: now}
	if err = (&CustomerRepository{db: r.db}).createWith(ctx, tx, customer); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM auth.customer_registration_challenges WHERE email=$1`, email); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return user, nil
}
