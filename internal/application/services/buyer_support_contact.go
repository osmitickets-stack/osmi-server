package services

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func supportChallengeKey(id uuid.UUID) [32]byte {
	return sha256.Sum256([]byte("osmi:buyer-support:contact:" + id.String()))
}

func lockApprovedSupport(ctx context.Context, tx pgx.Tx, receipt string) (uuid.UUID, supportReviewRow, error) {
	if len(receipt) != 43 {
		return uuid.Nil, supportReviewRow{}, ErrBuyerSupportDenied
	}
	digest := sha256.Sum256([]byte(receipt))
	var id uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id FROM billing.buyer_support_cases WHERE receipt_hash=$1
	  AND state='approved' AND receipt_expires_at>now() AND approved_until>now() FOR UPDATE`, digest[:]).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return id, supportReviewRow{}, ErrBuyerSupportDenied
	}
	if err != nil {
		return id, supportReviewRow{}, err
	}
	row, err := lockSupportReview(ctx, tx, id)
	if err != nil {
		return id, row, err
	}
	if row.First == nil || row.Second == nil || row.Order == nil || row.Payment == nil || *row.First == *row.Second {
		return id, row, ErrBuyerSupportDenied
	}
	for _, reviewer := range []int64{*row.First, *row.Second} {
		active, err := supportReviewerActive(ctx, tx, reviewer)
		if err != nil {
			return id, row, err
		}
		if !active {
			return id, row, ErrBuyerSupportDenied
		}
	}
	return id, row, nil
}

func (s *BuyerSupport) RequestContact(ctx context.Context, receipt, email string) error {
	email = strings.TrimSpace(email)
	if _, valid := recoveryMailboxKey(email); !valid {
		return ErrBuyerSupportInput
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	id, row, err := lockApprovedSupport(ctx, tx, receipt)
	if err != nil {
		return err
	}
	var original string
	err = tx.QueryRow(ctx, `SELECT customer_email::text FROM billing.orders WHERE id=$1`, *row.Order).Scan(&original)
	if err != nil {
		return err
	}
	oldKey, _ := recoveryMailboxKey(original)
	newKey, _ := recoveryMailboxKey(email)
	if oldKey == newKey {
		return ErrBuyerSupportInput
	}
	key := supportChallengeKey(id)
	tag, err := tx.Exec(ctx, `INSERT INTO billing.guest_purchase_challenges(mailbox_key,expires_at,purpose)
	  SELECT $1,least(approved_until,now()+interval '15 minutes'),'buyer_support'
	  FROM billing.buyer_support_cases WHERE id=$2 AND approved_until>now()+interval '20 seconds'
	  ON CONFLICT (mailbox_key) DO UPDATE SET expires_at=EXCLUDED.expires_at,created_at=now(),
	    challenge_hash=NULL,wrong_attempts=0,attempt_id=NULL,lease_until=NULL,delivery_status='pending',
	    window_count=CASE WHEN guest_purchase_challenges.window_at+interval '1 hour'<=now()
	      THEN 1 ELSE guest_purchase_challenges.window_count+1 END,
	    window_at=CASE WHEN guest_purchase_challenges.window_at+interval '1 hour'<=now()
	      THEN now() ELSE guest_purchase_challenges.window_at END
	  WHERE guest_purchase_challenges.purpose='buyer_support' AND guest_purchase_challenges.expires_at<=now()
	    AND guest_purchase_challenges.delivery_status<>'sending'
	    AND (guest_purchase_challenges.window_at+interval '1 hour'<=now() OR guest_purchase_challenges.window_count<3)`, key[:], id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return tx.Commit(ctx)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO billing.buyer_support_contact(case_id,challenge_key,recipient)
	  VALUES($1,$2,$3) ON CONFLICT(case_id) DO UPDATE SET recipient=EXCLUDED.recipient`, id, key[:], email); err != nil {
		return err
	}
	if err = supportAudit(ctx, tx, id, nil, "contact_requested", "control_of_mailbox"); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *BuyerSupport) VerifyContact(ctx context.Context, receipt, code string) (string, error) {
	if len(code) != 43 {
		return "", ErrBuyerSupportUnverified
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	id, row, err := lockApprovedSupport(ctx, tx, receipt)
	if err != nil {
		return "", err
	}
	key := supportChallengeKey(id)
	var expected []byte
	var live bool
	err = tx.QueryRow(ctx, `SELECT challenge_hash,expires_at>now() AND wrong_attempts<5 AND challenge_hash IS NOT NULL
	  AND delivery_status IN ('sending','accepted','acceptance_unknown','delayed','delivered')
	  FROM billing.guest_purchase_challenges WHERE mailbox_key=$1 AND purpose='buyer_support' FOR UPDATE`, key[:]).
		Scan(&expected, &live)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrBuyerSupportUnverified
	}
	if err != nil {
		return "", err
	}
	actual := sha256.Sum256([]byte(code))
	if !live || subtle.ConstantTimeCompare(expected, actual[:]) != 1 {
		if _, err = tx.Exec(ctx, `UPDATE billing.guest_purchase_challenges SET wrong_attempts=least(5,wrong_attempts+1)
		  WHERE mailbox_key=$1`, key[:]); err != nil {
			return "", err
		}
		if err = tx.Commit(ctx); err != nil {
			return "", err
		}
		return "", ErrBuyerSupportUnverified
	}
	if _, err = readSupportPayment(ctx, tx, "", row.Order, row.Payment); err != nil {
		return "", err
	}
	if err = assertSupportTicketScope(ctx, tx, id, *row.Order); err != nil {
		return "", err
	}
	token, err := randomGuestAccessToken()
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(token))
	statements := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO billing.guest_purchase_sessions(token_hash,mailbox_key,expires_at)
		  VALUES($1,$2,now()+$3::integer*interval '1 second')`, []any{digest[:], key[:], GuestRecoverySessionSeconds}},
		{`INSERT INTO billing.guest_purchase_session_orders(token_hash,order_id) VALUES($1,$2)`, []any{digest[:], *row.Order}},
		{`INSERT INTO billing.buyer_support_sessions(token_hash,case_id) VALUES($1,$2)`, []any{digest[:], id}},
		{`UPDATE billing.guest_purchase_challenges SET challenge_hash=NULL,expires_at=now()
		  WHERE mailbox_key=$1`, []any{key[:]}},
		{`DELETE FROM billing.buyer_support_contact WHERE case_id=$1`, []any{id}},
		{`UPDATE billing.buyer_support_cases SET state='access_issued',contact_verified_at=now(),updated_at=now()
		  WHERE id=$1`, []any{id}},
	}
	for _, statement := range statements {
		if _, err = tx.Exec(ctx, statement.query, statement.args...); err != nil {
			return "", err
		}
	}
	if err = supportAudit(ctx, tx, id, nil, "contact_verified", "control_of_mailbox"); err != nil {
		return "", err
	}
	if err = supportAudit(ctx, tx, id, nil, "access_issued", "limited_session"); err != nil {
		return "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", err
	}
	return token, nil
}
