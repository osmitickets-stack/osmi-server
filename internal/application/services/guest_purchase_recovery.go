package services

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
)

const GuestRecoverySessionSeconds = 30 * 60
const GuestRecoveryPageSize = 20

var (
	ErrGuestRecoveryDenied  = errors.New("guest recovery proof unavailable")
	ErrGuestRecoverySession = errors.New("guest recovery session unavailable")
	ErrGuestRecoveryTicket  = errors.New("guest recovery ticket unavailable")
	ErrGuestRecoveryInput   = errors.New("invalid guest recovery input")
)

type GuestPurchaseRecovery struct {
	db           *pgxpool.Pool
	buyerSupport *security.TicketCredentialService
}

func (s *GuestPurchaseRecovery) EnableBuyerSupport(credentials *security.TicketCredentialService) {
	s.buyerSupport = credentials
}

func NewGuestPurchaseRecovery(db *pgxpool.Pool) *GuestPurchaseRecovery {
	return &GuestPurchaseRecovery{db: db}
}

func recoveryMailboxKey(input string) ([32]byte, bool) {
	input = strings.TrimSpace(input)
	if len(input) > 254 || strings.Count(input, "@") != 1 {
		return [32]byte{}, false
	}
	for _, char := range input {
		if char < 33 || char > 126 {
			return [32]byte{}, false
		}
	}
	parsed, err := mail.ParseAddress(input)
	if err != nil || parsed.Address != input {
		return [32]byte{}, false
	}
	local, domain, _ := strings.Cut(input, "@")
	return sha256.Sum256([]byte("osmi:guest-purchase:" + local + "@" + strings.ToLower(domain))), true
}

// Start does the same database work for any well-formed mailbox. Purchase
// eligibility, suppression and delivery are exclusively asynchronous.
func (s *GuestPurchaseRecovery) Start(ctx context.Context, email string) error {
	key, valid := recoveryMailboxKey(email)
	if !valid {
		return nil
	}
	_, err := s.db.Exec(ctx, `INSERT INTO billing.guest_purchase_challenges(mailbox_key,expires_at)
	  VALUES ($1,now()+interval '15 minutes')
	  ON CONFLICT (mailbox_key) DO UPDATE SET
	    expires_at=EXCLUDED.expires_at,created_at=now(),challenge_hash=NULL,wrong_attempts=0,
	    attempt_id=NULL,lease_until=NULL,delivery_status='pending',
	    window_count=CASE WHEN guest_purchase_challenges.window_at+interval '1 hour'<=now()
	      THEN 1 ELSE guest_purchase_challenges.window_count+1 END,
	    window_at=CASE WHEN guest_purchase_challenges.window_at+interval '1 hour'<=now()
	      THEN now() ELSE guest_purchase_challenges.window_at END
	  WHERE guest_purchase_challenges.expires_at<=now()
	    AND guest_purchase_challenges.created_at+interval '1 minute'<=now()
	    AND guest_purchase_challenges.delivery_status<>'sending'
	    AND (guest_purchase_challenges.window_at+interval '1 hour'<=now() OR guest_purchase_challenges.window_count<3)`, key[:])
	return err
}

func (s *GuestPurchaseRecovery) Verify(ctx context.Context, email, code string) (string, error) {
	started := time.Now()
	key, valid := recoveryMailboxKey(email)
	if !valid || len(code) != 43 {
		return "", ErrGuestRecoveryDenied
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	// Give every syntactically valid mailbox the same lock/update path.
	// This placeholder never queues mail or consumes the hourly send budget.
	_, err = tx.Exec(ctx, `INSERT INTO billing.guest_purchase_challenges
	  (mailbox_key,created_at,expires_at,window_at,delivery_status)
	  VALUES ($1,now()-interval '1 minute',now(),now()-interval '1 hour','unavailable')
	  ON CONFLICT (mailbox_key) DO NOTHING`, key[:])
	if err != nil {
		return "", err
	}
	var expected []byte
	var live bool
	err = tx.QueryRow(ctx, `SELECT COALESCE(challenge_hash,decode(repeat('00',32),'hex')),
	  expires_at>now() AND wrong_attempts<5 AND challenge_hash IS NOT NULL
	    AND delivery_status IN ('sending','accepted','acceptance_unknown','delayed','delivered')
	  FROM billing.guest_purchase_challenges WHERE mailbox_key=$1 FOR UPDATE`, key[:]).Scan(&expected, &live)
	if err != nil {
		return "", err
	}
	actual := sha256.Sum256([]byte(code))
	if subtle.ConstantTimeCompare(expected, actual[:]) != 1 || !live {
		if _, err := tx.Exec(ctx, `UPDATE billing.guest_purchase_challenges SET wrong_attempts=least(5,wrong_attempts+1)
		  WHERE mailbox_key=$1`, key[:]); err != nil {
			return "", err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", err
		}
		// Keep durable updates outside the response's timing floor, with
		// the same error shape whether the mailbox has purchases or not.
		timer := time.NewTimer(time.Until(started.Add(80 * time.Millisecond)))
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
			return "", ErrGuestRecoveryDenied
		}
	}
	// Same random 256-bit opaque credential generator as refund follow-up,
	// with independently scoped tables and no shared token validation.
	token, err := randomGuestAccessToken()
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(token))
	_, err = tx.Exec(ctx, `INSERT INTO billing.guest_purchase_sessions(token_hash,mailbox_key,expires_at)
	  VALUES ($1,$2,now()+$3::integer*interval '1 second')`, digest[:], key[:], GuestRecoverySessionSeconds)
	if err != nil {
		return "", err
	}
	grants, err := tx.Exec(ctx, `INSERT INTO billing.guest_purchase_session_orders(token_hash,order_id)
	  SELECT $1,o.id FROM billing.guest_recoverable_orders o
	  JOIN billing.guest_purchase_challenges c ON c.mailbox_key=o.mailbox_key
	  WHERE o.mailbox_key=$2 AND o.created_at<=c.created_at
	    AND EXISTS(SELECT 1 FROM billing.guest_recoverable_tickets t WHERE t.order_id=o.id)`, digest[:], key[:])
	if err != nil {
		return "", err
	}
	if _, err = tx.Exec(ctx, `UPDATE billing.guest_purchase_challenges
	  SET challenge_hash=NULL,expires_at=now() WHERE mailbox_key=$1`, key[:]); err != nil {
		return "", err
	}
	if grants.RowsAffected() == 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM billing.guest_purchase_sessions WHERE token_hash=$1`, digest[:]); err != nil {
			return "", err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", err
		}
		return "", ErrGuestRecoveryDenied
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return token, nil
}

type RecoveredTicket struct {
	OrderID string
	Ticket  *entities.Ticket
}

const recoveredTicketQuery = `SELECT o.public_uuid::text,t.public_uuid::text,t.code,t.status,t.checked_in_at,
  t.final_price,t.currency,t.created_at,e.name,e.starts_at,e.timezone,COALESCE(e.venue_name,''),tt.name,
  o.payment_status,EXISTS (SELECT 1 FROM billing.refund_ticket_holds h WHERE h.ticket_id=t.id),
  CASE WHEN $3 THEN t.qr_code_data ELSE NULL END, ''::text
  FROM billing.guest_purchase_session_orders g
  JOIN billing.guest_recoverable_orders o ON o.id=g.order_id AND o.mailbox_key=$2
  JOIN billing.guest_recoverable_tickets t ON t.order_id=o.id
  JOIN ticketing.events e ON e.id=t.event_id
  JOIN ticketing.ticket_types tt ON tt.id=t.ticket_type_id
  WHERE g.token_hash=$1`

// Read rechecks both the verified grant and the live ownership/financial
// predicates in one read-only snapshot, including during transfer or refund.
func (s *GuestPurchaseRecovery) Read(ctx context.Context, token, reference string, detail bool) ([]RecoveredTicket, string, int32, error) {
	if len(token) != 43 {
		return nil, "", 0, ErrGuestRecoverySession
	}
	anchor := uuid.Nil
	if reference != "" || detail {
		var err error
		if anchor, err = uuid.Parse(reference); err != nil || anchor == uuid.Nil {
			return nil, "", 0, ErrGuestRecoveryInput
		}
	}
	digest := sha256.Sum256([]byte(token))
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, "", 0, err
	}
	defer tx.Rollback(ctx)
	var mailbox []byte
	var remaining int32
	err = tx.QueryRow(ctx, `SELECT mailbox_key,ceil(extract(epoch FROM expires_at-now()))::integer
	  FROM billing.guest_purchase_sessions WHERE token_hash=$1 AND expires_at>now()`, digest[:]).Scan(&mailbox, &remaining)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", 0, ErrGuestRecoverySession
	}
	if err != nil {
		return nil, "", 0, err
	}
	filter := " AND t.public_uuid>$4 ORDER BY t.public_uuid LIMIT $5"
	args := []any{digest[:], mailbox, detail, anchor}
	if detail {
		filter = " AND t.public_uuid=$4"
	} else {
		args = append(args, GuestRecoveryPageSize+1)
	}
	query := recoveredTicketQuery
	if s.buyerSupport != nil {
		// The normal mailbox predicate continues to govern ordinary A5.4
		// sessions. Support sessions use a different key and a live ticket
		// allowlist; a binary without support sees no matching tickets.
		query = strings.Replace(query,
			"JOIN billing.guest_recoverable_orders o ON o.id=g.order_id AND o.mailbox_key=$2",
			"LEFT JOIN billing.buyer_support_sessions bs ON bs.token_hash=g.token_hash "+
				"JOIN billing.guest_recoverable_orders o ON o.id=g.order_id AND (o.mailbox_key=$2 OR bs.case_id IS NOT NULL)", 1)
		query = strings.Replace(query,
			"JOIN ticketing.events e ON e.id=t.event_id",
			"LEFT JOIN billing.buyer_support_tickets alias ON alias.case_id=bs.case_id AND alias.ticket_id=t.id "+
				"JOIN ticketing.events e ON e.id=t.event_id", 1)
		query = strings.Replace(query, "CASE WHEN $3 THEN t.qr_code_data ELSE NULL END, ''::text",
			`CASE WHEN $3 AND bs.case_id IS NULL THEN t.qr_code_data ELSE NULL END,
			  CASE WHEN $3 AND alias.qr_source_sha256=public.digest(t.qr_code_data,'sha256')
			     THEN alias.qr_alias::text ELSE '' END`, 1)
		query += ` AND (bs.case_id IS NULL OR EXISTS (
		  SELECT 1 FROM billing.buyer_support_tickets bst
		  JOIN billing.buyer_support_cases bc ON bc.id=bst.case_id
		  WHERE bst.case_id=bs.case_id AND bst.ticket_id=t.id AND bc.state='access_issued'
		    AND t.status='sold' AND t.checked_in_at IS NULL))`
	}
	rows, err := tx.Query(ctx, query+filter, args...)
	if err != nil {
		return nil, "", 0, err
	}
	defer rows.Close()
	var tickets []RecoveredTicket
	for rows.Next() {
		item := RecoveredTicket{Ticket: &entities.Ticket{}}
		t := item.Ticket
		var alias string
		if err := rows.Scan(&item.OrderID, &t.PublicID, &t.Code, &t.Status, &t.CheckedInAt,
			&t.FinalPrice, &t.Currency, &t.CreatedAt, &t.EventName, &t.EventStartsAt, &t.EventTimezone,
			&t.Location, &t.TicketTypeName, &t.OrderPaymentStatus, &t.RefundHeld, &t.QRCodeData, &alias); err != nil {
			return nil, "", 0, err
		}
		if alias != "" && !t.RefundHeld {
			credential, err := s.buyerSupport.SignBuyerSupport(alias)
			if err != nil {
				return nil, "", 0, err
			}
			t.QRCodeData = &credential
		}
		tickets = append(tickets, item)
	}
	if err := rows.Err(); err != nil {
		return nil, "", 0, err
	}
	if detail && len(tickets) == 0 {
		return nil, "", 0, ErrGuestRecoveryTicket
	}
	if len(tickets) > GuestRecoveryPageSize {
		return tickets[:GuestRecoveryPageSize], tickets[GuestRecoveryPageSize-1].Ticket.PublicID, remaining, nil
	}
	return tickets, "", remaining, nil
}

func (s *GuestPurchaseRecovery) End(ctx context.Context, token string) error {
	if len(token) != 43 {
		return nil
	}
	digest := sha256.Sum256([]byte(token))
	_, err := s.db.Exec(ctx, `DELETE FROM billing.guest_purchase_sessions WHERE token_hash=$1`, digest[:])
	return err
}
