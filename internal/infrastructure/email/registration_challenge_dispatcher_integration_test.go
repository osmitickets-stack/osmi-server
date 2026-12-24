package email

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type syntheticRegistrationSender struct {
	mu    sync.Mutex
	calls int
	code  string
	fail  bool
}

func (s *syntheticRegistrationSender) SendCustomerRegistrationChallenge(_ string, code string, _ uuid.UUID) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.code = code
	if s.fail {
		return "", errors.New("synthetic timeout after acceptance")
	}
	return "ses-synthetic-registration", nil
}

func TestRegistrationChallengeWorkerIsolated(t *testing.T) {
	url := os.Getenv("OSMI_A5_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("isolated A5 database not configured")
	}
	config, err := pgxpool.ParseConfig(url)
	if err != nil || config.ConnConfig.Host != "127.0.0.1" || config.ConnConfig.Port != 55440 || config.ConnConfig.Database != "osmidb_test" || config.ConnConfig.User != "osmi" {
		t.Fatal("refusing non-isolated database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var marker string
	var version int
	var dirty bool
	if err = pool.QueryRow(ctx, `SELECT (SELECT marker FROM public.osmi_checkin_test_guard LIMIT 1),version,dirty FROM public.schema_migrations LIMIT 1`).Scan(&marker, &version, &dirty); err != nil || marker != "osmi-checkin-isolated-v1" || version != 29 || dirty {
		t.Fatal("isolated test guard or migration mismatch")
	}
	address := "a5-worker-" + uuid.NewString() + "@example.invalid"
	hash := recipientHash(address)
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_, _ = pool.Exec(cleanup, `DELETE FROM auth.customer_registration_challenges WHERE email=$1`, address)
		_, _ = pool.Exec(cleanup, `DELETE FROM auth.customer_registration_send_attempts WHERE recipient_sha256=$1`, hash)
	})
	insert := func() {
		t.Helper()
		_, err := pool.Exec(ctx, `INSERT INTO auth.customer_registration_challenges(email,full_name,password_hash,expires_at) VALUES($1,'Synthetic','synthetic-hash',now()+interval '15 minutes')`, address)
		if err != nil {
			t.Fatal(err)
		}
	}
	state := func() (string, []byte) {
		t.Helper()
		var status string
		var digest []byte
		if err := pool.QueryRow(ctx, `SELECT delivery_status,challenge_hash FROM auth.customer_registration_challenges WHERE email=$1`, address).Scan(&status, &digest); err != nil {
			t.Fatal(err)
		}
		return status, digest
	}
	insert()
	sender := &syntheticRegistrationSender{}
	dispatcher := NewRegistrationChallengeDispatcher(pool, sender)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := dispatcher.ProcessOne(ctx)
			if err != nil {
				t.Errorf("concurrent dispatch: %v", err)
			}
		}()
	}
	wg.Wait()
	status, digest := state()
	codeHash := sha256.Sum256([]byte(sender.code))
	if sender.calls != 1 || status != "accepted" || len(sender.code) != 43 || len(digest) != 32 || string(digest) != string(codeHash[:]) {
		t.Fatal("concurrent dispatch created duplicate or lost code hash")
	}
	if processed, err := dispatcher.ProcessOne(ctx); err != nil || processed || sender.calls != 1 {
		t.Fatal("accepted code sent again")
	}
	_, err = pool.Exec(ctx, `DELETE FROM auth.customer_registration_challenges WHERE email=$1`, address)
	if err != nil {
		t.Fatal(err)
	}
	insert()
	sender.fail = true
	if processed, err := dispatcher.ProcessOne(ctx); err != nil || !processed {
		t.Fatalf("uncertain send: %v", err)
	}
	status, _ = state()
	if status != "acceptance_unknown" || sender.calls != 2 {
		t.Fatal("uncertain send was not held")
	}
	if processed, err := dispatcher.ProcessOne(ctx); err != nil || processed || sender.calls != 2 {
		t.Fatal("uncertain send retried blindly")
	}
	_, err = pool.Exec(ctx, `DELETE FROM auth.customer_registration_challenges WHERE email=$1`, address)
	if err != nil {
		t.Fatal(err)
	}
	insert()
	claimed, err := dispatcher.claim(ctx)
	if err != nil || claimed != address {
		t.Fatalf("prepare claim: %v", err)
	}
	_, err = pool.Exec(ctx, `UPDATE auth.customer_registration_challenges SET lease_until=now()-interval '1 second' WHERE email=$1`, address)
	if err != nil {
		t.Fatal(err)
	}
	if err = dispatcher.HoldExpiredLeases(ctx); err != nil {
		t.Fatal(err)
	}
	status, _ = state()
	if status != "pending" {
		t.Fatal("safe preparation was not recovered")
	}
	if processed, err := dispatcher.ProcessOne(ctx); err != nil || !processed {
		t.Fatalf("recovered preparation: %v", err)
	}
	_, err = pool.Exec(ctx, `UPDATE auth.customer_registration_challenges SET delivery_status='sending',lease_until=now()-interval '1 second' WHERE email=$1`, address)
	if err != nil {
		t.Fatal(err)
	}
	if err = dispatcher.HoldExpiredLeases(ctx); err != nil {
		t.Fatal(err)
	}
	status, _ = state()
	if status != "acceptance_unknown" {
		t.Fatal("expired sending lease retried instead of being held")
	}
	var auditStatus string
	if err = pool.QueryRow(ctx, `SELECT status FROM auth.customer_registration_send_attempts
		WHERE recipient_sha256=$1 ORDER BY created_at DESC LIMIT 1`, hash).Scan(&auditStatus); err != nil || auditStatus != "acceptance_unknown" {
		t.Fatalf("expired send audit was not held: %v", err)
	}
}
