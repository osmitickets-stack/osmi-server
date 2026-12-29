package email

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRegistrationSESEventIsolated(t *testing.T) {
	url := os.Getenv("OSMI_A5_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("isolated A5 database not configured")
	}
	config, err := pgxpool.ParseConfig(url)
	if err != nil || config.ConnConfig.Host != "127.0.0.1" || config.ConnConfig.Port != 55440 ||
		config.ConnConfig.Database != "osmidb_test" || config.ConnConfig.User != "osmi" {
		t.Fatal("refusing non-isolated A5 database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var database, marker string
	var version int
	var dirty bool
	if err = pool.QueryRow(ctx, `SELECT current_database(),(SELECT marker FROM public.osmi_checkin_test_guard LIMIT 1),
		(SELECT version FROM public.schema_migrations LIMIT 1),(SELECT dirty FROM public.schema_migrations LIMIT 1)`).Scan(&database, &marker, &version, &dirty); err != nil || database != "osmidb_test" || marker != "osmi-checkin-isolated-v1" || version != 29 || dirty {
		t.Fatal("refusing database without A5 test guard and migration 29")
	}
	address := "a5-ses-" + uuid.NewString() + "@example.invalid"
	attempt := uuid.New()
	messageID := "ses-synthetic-" + uuid.NewString()
	_, err = pool.Exec(ctx, `INSERT INTO auth.customer_registration_send_attempts(id,recipient_sha256)
		VALUES($1,$2)`, attempt, recipientHash(address))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_, _ = pool.Exec(cleanup, `DELETE FROM auth.customer_registration_send_attempts WHERE id=$1`, attempt)
		_, _ = pool.Exec(cleanup, `DELETE FROM notifications.email_suppressions WHERE recipient_sha256=$1`, recipientHash(address))
	})
	makeEvent := func(kind, recipient string) *SESEvent {
		event := &SESEvent{EventType: kind, AttemptID: attempt}
		event.Mail.MessageID = messageID
		event.Mail.Destination = []string{recipient}
		return event
	}
	outbox := NewTicketEmailOutbox(pool)
	if err = outbox.RecordSESEvent(ctx, makeEvent("Send", address)); err != nil {
		t.Fatalf("send classification: %v", err)
	}
	if err = outbox.RecordSESEvent(ctx, makeEvent("Delivery", address)); err != nil {
		t.Fatalf("delivery classification: %v", err)
	}
	var status string
	var eventAt time.Time
	if err = pool.QueryRow(ctx, `SELECT status,last_event_at FROM auth.customer_registration_send_attempts WHERE id=$1`, attempt).Scan(&status, &eventAt); err != nil || status != "delivered" {
		t.Fatalf("registration event state: %s %v", status, err)
	}
	if err = outbox.RecordSESEvent(ctx, makeEvent("Send", address)); err != nil {
		t.Fatal(err)
	}
	var repeatedAt time.Time
	if err = pool.QueryRow(ctx, `SELECT status,last_event_at FROM auth.customer_registration_send_attempts WHERE id=$1`, attempt).Scan(&status, &repeatedAt); err != nil || status != "delivered" || !eventAt.Equal(repeatedAt) {
		t.Fatal("repeated or out-of-order event changed delivery state")
	}
	if err = outbox.RecordSESEvent(ctx, makeEvent("Delivery", "other@example.invalid")); err == nil {
		t.Fatal("event from another mailbox was accepted")
	}
	unknown := makeEvent("Send", address)
	unknown.AttemptID = uuid.New()
	if err = outbox.RecordSESEvent(ctx, unknown); !errors.Is(err, ErrUntrackedSESEvent) {
		t.Fatal("unknown attempt was attributed to registration")
	}
}
