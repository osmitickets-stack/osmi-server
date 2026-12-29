package email

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestA56OutboxUncertaintyAndFeedbackOnAccumulatedSchema(t *testing.T) {
	dsn := os.Getenv("OSMI_A56_DATABASE_URL")
	if dsn == "" {
		t.Skip("isolated A5.6 database not configured")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || cfg.ConnConfig.Host != "127.0.0.1" || cfg.ConnConfig.Port != 55440 ||
		cfg.ConnConfig.Database != "osmidb_a56" || cfg.ConnConfig.User != "osmi" || cfg.ConnConfig.Password != "" {
		t.Fatal("refusing a non-A5.6 database target")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("local PostgreSQL unavailable")
	}
	defer pool.Close()
	var guard string
	err = pool.QueryRow(ctx, `SELECT marker FROM public.osmi_checkin_test_guard
	    WHERE EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=32 AND NOT dirty)`).Scan(&guard)
	if err != nil || guard != "osmi-a56-isolated-v1" {
		t.Fatal("refusing database without schema 32 and the A5.6 marker")
	}
	address := "a56-outbox-" + uuid.NewString() + "@example.invalid"
	var orderID int64
	err = pool.QueryRow(ctx, `INSERT INTO billing.orders(customer_email,subtotal,total_amount,currency,status,payment_status)
	    VALUES($1,25,25,'MXN','completed','paid') RETURNING id`, address).Scan(&orderID)
	if err != nil {
		t.Fatal("could not create the synthetic historical order")
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := pool.Exec(cleanup, `DELETE FROM billing.orders WHERE id=$1 AND customer_email=$2`, orderID, address); err != nil {
			t.Error("remove only the synthetic outbox order")
		}
		if _, err := pool.Exec(cleanup, `DELETE FROM notifications.email_suppressions WHERE recipient_sha256=$1`, recipientHash(address)); err != nil {
			t.Error("remove only the synthetic suppression")
		}
	}()
	immutableOrder := func() string {
		t.Helper()
		var row string
		if err := pool.QueryRow(ctx, `SELECT row_to_json(o)::text FROM billing.orders o WHERE id=$1`, orderID).Scan(&row); err != nil {
			t.Fatal("read guarded order")
		}
		return row
	}
	start := immutableOrder()
	outbox := NewTicketEmailOutbox(pool)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	for i := 0; i < 2; i++ {
		if err := outbox.EnqueueTx(ctx, tx, orderID); err != nil {
			t.Fatal("idempotent enqueue failed")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	job, err := outbox.ClaimNext(ctx)
	if err != nil || job == nil || job.OrderID != orderID || job.AttemptNumber != 1 || job.MaxAttempts != 5 {
		t.Fatal("unexpected job in the isolated A3/A5.6 pipeline")
	}
	if err := outbox.BeginSend(ctx, job); err != nil {
		t.Fatal("begin synthetic attempt")
	}
	if err := outbox.HoldUncertain(ctx, job, "synthetic_timeout"); err != nil {
		t.Fatal("hold synthetic uncertain attempt")
	}
	if retry, err := outbox.ClaimNext(ctx); err != nil || retry != nil {
		t.Fatal("uncertain email was eligible for automatic resend")
	}
	var event SESEvent
	event.AttemptID = job.AttemptID
	event.Mail.MessageID = "synthetic-" + uuid.NewString()
	event.Mail.Destination = []string{address}
	for _, kind := range []string{"Delivery", "Delivery", "Complaint", "Send"} {
		event.EventType = kind
		if err := outbox.RecordSESEvent(ctx, &event); err != nil {
			t.Fatalf("process a synthetic %s transition", kind)
		}
	}
	var state, reason string
	var attempts, jobs int
	err = pool.QueryRow(ctx, `SELECT j.status, j.attempts,
	 (SELECT count(*) FROM notifications.ticket_email_jobs WHERE order_id=$1),
	 (SELECT reason FROM notifications.email_suppressions WHERE recipient_sha256=$2)
	 FROM notifications.ticket_email_jobs j WHERE j.order_id=$1`, orderID, recipientHash(address)).Scan(&state, &attempts, &jobs, &reason)
	if err != nil || state != "complained" || attempts != 1 || jobs != 1 || reason != "complaint" || start != immutableOrder() {
		t.Fatal("late feedback, idempotency or paid-order isolation was broken")
	}
	t.Log("A56_A3_OUTBOX_SCHEMA32_UNCERTAIN_FEEDBACK_AND_SUPPRESSION=PASS")
}
