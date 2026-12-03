package email

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type a3FakeSender struct {
	mu    sync.Mutex
	calls int
	send  func(uuid.UUID, int) (string, error)
}

func (s *a3FakeSender) SendOrderTicketsEmailWithAttempt(_ string, _ string, _ string, _ []TicketEmailItem, attempt uuid.UUID) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return s.send(attempt, s.calls)
}

func (s *a3FakeSender) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func a3TestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("OSMI_ISOLATED_FEEDBACK_DATABASE_URL")
	if url == "" {
		t.Skip("isolated A3 PostgreSQL not configured")
	}
	port, err := strconv.Atoi(os.Getenv("OSMI_ISOLATED_FEEDBACK_PORT"))
	if err != nil {
		t.Fatal("invalid isolated port")
	}
	config, err := pgxpool.ParseConfig(url)
	if err != nil || config.ConnConfig.Host != "127.0.0.1" ||
		int(config.ConnConfig.Port) != port || config.ConnConfig.Database != "osmidb_test" ||
		config.ConnConfig.User != "postgres" {
		t.Fatal("refusing non-isolated database")
	}
	config.MaxConns = 16
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var database, marker string
	if err := pool.QueryRow(context.Background(),
		"SELECT current_database(), marker FROM public.osmi_ses_feedback_test_guard",
	).Scan(&database, &marker); err != nil ||
		database != "osmidb_test" || marker != "osmi-a3-isolated-v1" {
		t.Fatal("refusing database without A3 disposable guard")
	}
	return pool
}

var a3Sequence atomic.Int64

func a3CreateJob(t *testing.T, pool *pgxpool.Pool) (int64, int64, string) {
	t.Helper()
	ctx := context.Background()
	id := time.Now().UnixNano() + a3Sequence.Add(1)
	address := fmt.Sprintf("a3-%d@example.invalid", id)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `INSERT INTO billing.orders(id,customer_email,customer_name)
		VALUES ($1,$2,'A3 Test')`, id, address)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO ticketing.events(id,name,starts_at)
		VALUES (1,'A3 isolated event',now()+interval '1 day')
		ON CONFLICT (id) DO NOTHING`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO ticketing.ticket_types(id,name)
		VALUES (1,'General') ON CONFLICT (id) DO NOTHING`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO ticketing.tickets
		(id,order_id,ticket_type_id,event_id,code,status,qr_code_data)
		VALUES ($1,$1,1,1,$2,'sold','a3-isolated-credential')`,
		id, fmt.Sprintf("A3-%d", id))
	if err != nil {
		t.Fatal(err)
	}
	if err := NewTicketEmailOutbox(pool).EnqueueTx(ctx, tx, id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var jobID int64
	if err := pool.QueryRow(ctx,
		"SELECT id FROM notifications.ticket_email_jobs WHERE order_id=$1", id,
	).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	return id, jobID, address
}

func a3JobState(t *testing.T, pool *pgxpool.Pool, id int64) (string, int, uuid.UUID, bool) {
	t.Helper()
	var status string
	var attempts int
	var attempt uuid.UUID
	var nextIsNull bool
	if err := pool.QueryRow(context.Background(), `
		SELECT status,attempts,current_attempt_id,next_attempt_at IS NULL
		FROM notifications.ticket_email_jobs WHERE id=$1`, id,
	).Scan(&status, &attempts, &attempt, &nextIsNull); err != nil {
		t.Fatal(err)
	}
	return status, attempts, attempt, nextIsNull
}

func a3Feedback(t *testing.T, attempt uuid.UUID, address, messageID, kind string) *SESEvent {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"eventType": kind,
		"mail": map[string]any{
			"messageId":   messageID,
			"destination": []string{address},
			"tags":        map[string][]string{"osmi_attempt_id": {attempt.String()}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	event, err := DecodeSESEvent(raw)
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func TestA3OutboxPostgresIntegration(t *testing.T) {
	pool := a3TestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	outbox := NewTicketEmailOutbox(pool)

	t.Run("SES accepted then timeout is never resent", func(t *testing.T) {
		_, jobID, address := a3CreateJob(t, pool)
		sender := &a3FakeSender{send: func(uuid.UUID, int) (string, error) {
			return "", sendFailure(SendAcceptanceUnknown, "ses_outcome_unknown")
		}}
		dispatcher := NewTicketEmailDispatcher(pool, sender)
		if processed, err := dispatcher.ProcessOne(ctx); !processed || err == nil {
			t.Fatal("uncertain SES outcome was not recorded")
		}
		status, attempts, attempt, nextIsNull := a3JobState(t, pool, jobID)
		if status != "acceptance_unknown" || attempts != 1 || !nextIsNull {
			t.Fatalf("uncertain state = %s/%d/nextNull=%t", status, attempts, nextIsNull)
		}
		if processed, err := dispatcher.ProcessOne(ctx); processed || err != nil || sender.callCount() != 1 {
			t.Fatal("uncertain send was retried automatically")
		}
		if err := outbox.RecordSESEvent(ctx, a3Feedback(t, attempt, address, "a3-accepted-timeout", "Delivery")); err != nil {
			t.Fatal(err)
		}
		status, attempts, _, _ = a3JobState(t, pool, jobID)
		if status != "delivered" || attempts != 1 || sender.callCount() != 1 {
			t.Fatal("late SES feedback did not reconcile the held attempt")
		}
	})

	t.Run("expired lease is held and cannot be claimed", func(t *testing.T) {
		_, jobID, address := a3CreateJob(t, pool)
		job, err := outbox.ClaimNext(ctx)
		if err != nil || job == nil || job.ID != jobID {
			t.Fatal("failed to claim isolated job", err)
		}
		if err := outbox.BeginSend(ctx, job); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE notifications.ticket_email_jobs
			SET lease_until=now()-interval '1 second' WHERE id=$1`, jobID); err != nil {
			t.Fatal(err)
		}
		if err := outbox.HoldExpiredLeases(ctx); err != nil {
			t.Fatal(err)
		}
		status, attempts, attempt, nextIsNull := a3JobState(t, pool, jobID)
		if status != "acceptance_unknown" || attempts != 1 || !nextIsNull || attempt != job.AttemptID {
			t.Fatal("expired lease was not preserved")
		}
		if next, err := outbox.ClaimNext(ctx); err != nil || next != nil {
			t.Fatal("expired lease produced an automatic second attempt", err)
		}
		if err := outbox.RecordSESEvent(ctx, a3Feedback(t, attempt, address, "a3-after-crash", "Send")); err != nil {
			t.Fatal(err)
		}
		status, attempts, _, _ = a3JobState(t, pool, jobID)
		if status != "accepted" || attempts != 1 {
			t.Fatal("late SES Send did not reconcile expired lease")
		}
	})

	t.Run("crash before SES call retries safely", func(t *testing.T) {
		_, jobID, _ := a3CreateJob(t, pool)
		job, err := outbox.ClaimNext(ctx)
		if err != nil || job == nil || job.ID != jobID {
			t.Fatal("failed to claim isolated job", err)
		}
		status, attempts, _, _ := a3JobState(t, pool, jobID)
		if status != "preparing" || attempts != 1 {
			t.Fatal("claim entered send window before SES preparation")
		}
		if _, err := pool.Exec(ctx, `UPDATE notifications.ticket_email_jobs
			SET lease_until=now()-interval '1 second' WHERE id=$1`, jobID); err != nil {
			t.Fatal(err)
		}
		if err := outbox.HoldExpiredLeases(ctx); err != nil {
			t.Fatal(err)
		}
		status, attempts, _, nextIsNull := a3JobState(t, pool, jobID)
		if status != "retrying" || attempts != 1 || nextIsNull {
			t.Fatal("safe preparation failure was held unnecessarily")
		}
		if err := outbox.BeginSend(ctx, job); err == nil {
			t.Fatal("expired preparation was allowed to call SES")
		}
		if _, err := pool.Exec(ctx, `UPDATE notifications.ticket_email_jobs
			SET next_attempt_at=now()-interval '1 second' WHERE id=$1`, jobID); err != nil {
			t.Fatal(err)
		}
		next, err := outbox.ClaimNext(ctx)
		if err != nil || next == nil || next.ID != jobID ||
			next.AttemptNumber != 2 || next.AttemptID == job.AttemptID {
			t.Fatal("pre-send crash did not create a bounded new attempt", err)
		}
	})

	t.Run("late SES API success reconciles held lease", func(t *testing.T) {
		_, jobID, _ := a3CreateJob(t, pool)
		job, err := outbox.ClaimNext(ctx)
		if err != nil || job == nil || job.ID != jobID {
			t.Fatal("failed to claim isolated job", err)
		}
		if err := outbox.BeginSend(ctx, job); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE notifications.ticket_email_jobs
			SET lease_until=now()-interval '1 second' WHERE id=$1`, jobID); err != nil {
			t.Fatal(err)
		}
		if err := outbox.HoldExpiredLeases(ctx); err != nil {
			t.Fatal(err)
		}
		if err := outbox.MarkAccepted(ctx, job, "a3-late-api-ack"); err != nil {
			t.Fatal("late SES success could not reconcile held attempt:", err)
		}
		status, attempts, _, nextIsNull := a3JobState(t, pool, jobID)
		if status != "accepted" || attempts != 1 || !nextIsNull {
			t.Fatal("late SES success left job uncertain")
		}
	})

	t.Run("explicit throttling retries but respects five attempt limit", func(t *testing.T) {
		_, jobID, _ := a3CreateJob(t, pool)
		sender := &a3FakeSender{send: func(uuid.UUID, int) (string, error) {
			return "", sendFailure(SendRetrySafe, "ses_throttled")
		}}
		dispatcher := NewTicketEmailDispatcher(pool, sender)
		for attempt := 1; attempt <= 5; attempt++ {
			if processed, err := dispatcher.ProcessOne(ctx); !processed || err == nil {
				t.Fatalf("attempt %d was not handled", attempt)
			}
			status, attempts, _, nextIsNull := a3JobState(t, pool, jobID)
			want := "retrying"
			if attempt == 5 {
				want = "exhausted"
			}
			if status != want || attempts != attempt || nextIsNull != (attempt == 5) {
				t.Fatalf("attempt %d state=%s/%d/nextNull=%t", attempt, status, attempts, nextIsNull)
			}
			if attempt < 5 {
				if _, err := pool.Exec(ctx, `UPDATE notifications.ticket_email_jobs
					SET next_attempt_at=now()-interval '1 second' WHERE id=$1`, jobID); err != nil {
					t.Fatal(err)
				}
			}
		}
		if processed, err := dispatcher.ProcessOne(ctx); processed || err != nil || sender.callCount() != 5 {
			t.Fatal("exhausted job was sent a sixth time")
		}
	})

	t.Run("definitive rejection does not retry", func(t *testing.T) {
		_, jobID, _ := a3CreateJob(t, pool)
		sender := &a3FakeSender{send: func(uuid.UUID, int) (string, error) {
			return "", sendFailure(SendDefinitive, "ses_rejected")
		}}
		dispatcher := NewTicketEmailDispatcher(pool, sender)
		if processed, err := dispatcher.ProcessOne(ctx); !processed || err == nil {
			t.Fatal("definitive rejection was not handled")
		}
		status, attempts, _, nextIsNull := a3JobState(t, pool, jobID)
		if status != "rejected" || attempts != 1 || !nextIsNull {
			t.Fatal("rejection was scheduled for retry")
		}
	})

	t.Run("concurrent workers make one SES call", func(t *testing.T) {
		_, jobID, _ := a3CreateJob(t, pool)
		sender := &a3FakeSender{send: func(uuid.UUID, int) (string, error) {
			return "a3-one-message", nil
		}}
		dispatcher := NewTicketEmailDispatcher(pool, sender)
		var workers sync.WaitGroup
		errs := make(chan error, 8)
		for i := 0; i < 8; i++ {
			workers.Add(1)
			go func() {
				defer workers.Done()
				_, err := dispatcher.ProcessOne(ctx)
				if err != nil {
					errs <- err
				}
			}()
		}
		workers.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
		status, attempts, _, _ := a3JobState(t, pool, jobID)
		if status != "accepted" || attempts != 1 || sender.callCount() != 1 {
			t.Fatal("concurrent dispatch duplicated the send")
		}
	})

	t.Run("mixed DLQ archive recovers only selected event", func(t *testing.T) {
		_, firstID, firstAddress := a3CreateJob(t, pool)
		_, secondID, secondAddress := a3CreateJob(t, pool)
		first, err := outbox.ClaimNext(ctx)
		if err != nil || first == nil || first.ID != firstID {
			t.Fatal("failed to claim first isolated job", err)
		}
		second, err := outbox.ClaimNext(ctx)
		if err != nil || second == nil || second.ID != secondID {
			t.Fatal("failed to claim second isolated job", err)
		}
		if err := outbox.BeginSend(ctx, first); err != nil {
			t.Fatal(err)
		}
		if err := outbox.BeginSend(ctx, second); err != nil {
			t.Fatal(err)
		}
		body := func(attempt uuid.UUID, address, messageID string) string {
			raw, err := json.Marshal(map[string]any{
				"eventType": "Delivery",
				"mail": map[string]any{
					"messageId":   messageID,
					"destination": []string{address},
					"tags":        map[string][]string{"osmi_attempt_id": {attempt.String()}},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			return string(raw)
		}
		firstBody := body(first.AttemptID, firstAddress, "a3-selected")
		secondBody := body(second.AttemptID, secondAddress, "a3-unselected")
		untrackedBody := `{"eventType":"Send","mail":{"messageId":"a3-untracked","tags":{}}}`
		const sourceARN = "arn:aws:sqs:us-east-1:111122223333:a3-source"
		const queueARN = "arn:aws:sqs:us-east-1:111122223333:a3-dlq"
		archiveMessage := func(id, value string) map[string]any {
			checksum := md5.Sum([]byte(value))
			return map[string]any{
				"Body": value, "MD5OfBody": hex.EncodeToString(checksum[:]),
				"MessageId":  id,
				"Attributes": map[string]string{"DeadLetterQueueSourceArn": sourceARN},
			}
		}
		archive, err := json.Marshal(map[string]any{
			"account": "111122223333", "region": "us-east-1", "queue_arn": queueARN,
			"messages": []map[string]any{
				archiveMessage("a3-sqs-1", firstBody),
				archiveMessage("a3-sqs-2", secondBody),
				archiveMessage("a3-sqs-3", untrackedBody),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		archiveHash := sha256.Sum256(archive)
		selectedHash := sha256.Sum256([]byte(firstBody))
		untrackedHash := sha256.Sum256([]byte(untrackedBody))
		archiveSHA := hex.EncodeToString(archiveHash[:])
		selectedSHA := hex.EncodeToString(selectedHash[:])
		if err := outbox.RecoverSelectedArchivedEvent(
			ctx, archive, archiveSHA, selectedSHA,
			"111122223333", "us-east-1", queueARN, sourceARN, "A3-ISOLATED-APPROVAL",
		); err != nil {
			t.Fatal(err)
		}
		status, attempts, _, _ := a3JobState(t, pool, firstID)
		otherStatus, otherAttempts, _, _ := a3JobState(t, pool, secondID)
		if status != "delivered" || attempts != 1 ||
			otherStatus != "sending" || otherAttempts != 1 {
			t.Fatal("selective recovery changed the wrong job")
		}
		var auditRows int
		if err := pool.QueryRow(ctx, `SELECT count(*)
			FROM notifications.email_dlq_recovery_audit
			WHERE body_sha256=$1 AND attempt_id=$2
			  AND approval_ref='A3-ISOLATED-APPROVAL'`,
			selectedSHA, first.AttemptID).Scan(&auditRows); err != nil || auditRows != 1 {
			t.Fatal("selected recovery was not audited atomically", err)
		}
		var eventAt time.Time
		if err := pool.QueryRow(ctx, `SELECT last_event_at FROM notifications.ticket_email_jobs
			WHERE id=$1`, firstID).Scan(&eventAt); err != nil {
			t.Fatal(err)
		}
		if err := outbox.RecoverSelectedArchivedEvent(
			ctx, archive, archiveSHA, selectedSHA,
			"111122223333", "us-east-1", queueARN, sourceARN, "A3-ISOLATED-APPROVAL",
		); err != nil {
			t.Fatal(err)
		}
		var after time.Time
		if err := pool.QueryRow(ctx, `SELECT last_event_at FROM notifications.ticket_email_jobs
			WHERE id=$1`, firstID).Scan(&after); err != nil || !after.Equal(eventAt) {
			t.Fatal("duplicate recovery changed audit timestamp", err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM notifications.email_dlq_recovery_audit
			WHERE body_sha256=$1`, selectedSHA).Scan(&auditRows); err != nil || auditRows != 1 {
			t.Fatal("duplicate recovery created a second audit row", err)
		}
		if err := outbox.RecoverSelectedArchivedEvent(
			ctx, archive, archiveSHA, hex.EncodeToString(untrackedHash[:]),
			"111122223333", "us-east-1", queueARN, sourceARN, "A3-ISOLATED-APPROVAL",
		); err == nil {
			t.Fatal("untracked SES event was recovered")
		}
		if err := outbox.RecoverSelectedArchivedEvent(
			ctx, archive, "invalid-archive-hash", selectedSHA,
			"111122223333", "us-east-1", queueARN, sourceARN, "A3-ISOLATED-APPROVAL",
		); err == nil {
			t.Fatal("altered archive was accepted")
		}
		otherStatus, otherAttempts, _, _ = a3JobState(t, pool, secondID)
		if otherStatus != "sending" || otherAttempts != 1 {
			t.Fatal("unselected DLQ message was applied")
		}
	})

}
