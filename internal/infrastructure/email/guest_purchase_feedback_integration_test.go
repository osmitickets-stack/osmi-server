package email

import (
	"context"
	"crypto/sha256"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestGuestPurchaseFeedbackAndExpiredLeaseIsolated(t *testing.T) {
	dsn := os.Getenv("OSMI_A54_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated A5.4 PostgreSQL URL is not configured")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || cfg.ConnConfig.Host != "127.0.0.1" || cfg.ConnConfig.Port != 55440 ||
		cfg.ConnConfig.Database != "osmidb_a54" || cfg.ConnConfig.User != "osmi" {
		t.Fatal("refusing non-isolated A5.4 database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var guard string
	if err := pool.QueryRow(ctx, `SELECT marker FROM public.osmi_checkin_test_guard
	  WHERE EXISTS(SELECT 1 FROM public.schema_migrations WHERE version=30 AND NOT dirty)`).Scan(&guard); err != nil || guard != "osmi-a54-isolated-v1" {
		t.Fatal("refusing database without A5.4 marker and clean migration")
	}
	id := uuid.New()
	mailbox := "a54-feedback-" + id.String() + "@example.invalid"
	digest := sha256.Sum256([]byte("osmi:guest-purchase:" + mailbox))
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		queries := []struct {
			s   string
			key any
		}{
			{`DELETE FROM billing.guest_purchase_challenges WHERE mailbox_key=$1`, digest[:]},
			{`DELETE FROM billing.guest_purchase_send_attempts WHERE id=$1`, id},
			{`DELETE FROM notifications.email_suppressions WHERE recipient_sha256=$1`, recipientHash(mailbox)},
		}
		for _, q := range queries {
			if _, err := pool.Exec(cleanup, q.s, q.key); err != nil {
				t.Error("remove synthetic guest feedback fixture")
			}
		}
	})
	if _, err := pool.Exec(ctx, `INSERT INTO billing.guest_purchase_send_attempts(id,recipient_sha256,status)
	  VALUES($1,$2,'sending')`, id, recipientHash(mailbox)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO billing.guest_purchase_challenges(mailbox_key,challenge_hash,attempt_id,
	  delivery_status,expires_at,lease_until) VALUES($1,$1,$2,'sending',now()+interval '5 minutes',now()-interval '1 second')`,
		digest[:], id); err != nil {
		t.Fatal(err)
	}
	dispatcher := NewGuestPurchaseDispatcher(pool, nil)
	if err := dispatcher.Maintain(ctx); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		var challenge, attempt string
		var lease bool
		if err := pool.QueryRow(ctx, `SELECT c.delivery_status,a.status,c.lease_until IS NULL FROM
		  billing.guest_purchase_challenges c JOIN billing.guest_purchase_send_attempts a ON a.id=c.attempt_id
		  WHERE c.mailbox_key=$1`, digest[:]).Scan(&challenge, &attempt, &lease); err != nil || challenge != want || attempt != want || !lease {
			t.Fatalf("guest recovery feedback did not retain %s: %v", want, err)
		}
	}
	check("acceptance_unknown")
	outbox := NewTicketEmailOutbox(pool)
	event := &SESEvent{AttemptID: id, EventType: "Delivery"}
	event.Mail.MessageID = "synthetic-" + id.String()
	event.Mail.Destination = []string{mailbox}
	for _, kind := range []string{"Delivery", "Delivery", "Send", "Complaint", "Send"} {
		event.EventType = kind
		if err := outbox.RecordSESEvent(ctx, event); err != nil {
			t.Fatalf("guest %s feedback failed: %v", kind, err)
		}
	}
	check("complained")
	var reason string
	if err := pool.QueryRow(ctx, `SELECT reason FROM notifications.email_suppressions WHERE recipient_sha256=$1`,
		recipientHash(mailbox)).Scan(&reason); err != nil || reason != "complaint" {
		t.Fatal("verified complaint did not apply recipient suppression")
	}
	event.Mail.Destination = []string{"other-synthetic@example.invalid"}
	if err := outbox.RecordSESEvent(ctx, event); err == nil {
		t.Fatal("feedback for unrelated mailbox mutated the attempt")
	}
	check("complained")
}
