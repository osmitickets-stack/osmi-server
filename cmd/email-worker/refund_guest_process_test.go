package main

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/email"
)

// Run the real Worker cycle in a separate test binary. Only its AWS transport
// is replaced. The release build cannot include this entry point.
func TestA5RefundGuestWorkerProcess(t *testing.T) {
	db, marker, version := expectedWorkerFixture("osmidb_test", "osmi-checkin-isolated-v1", 29)
	runIsolatedEmailWorker(t, db, marker, version, func(ctx context.Context, pool *pgxpool.Pool, sender *email.SESClient) error {
		if !refundDispatchEnabled() {
			return nil
		}
		return runRefundGuestCycle(ctx, email.NewRefundGuestDispatcher(pool, sender))
	})
}

func TestA5GuestPurchaseWorkerProcess(t *testing.T) {
	db, marker, version := expectedWorkerFixture("osmidb_a54", "osmi-a54-isolated-v1", 30)
	runIsolatedEmailWorker(t, db, marker, version, func(ctx context.Context, pool *pgxpool.Pool, sender *email.SESClient) error {
		if os.Getenv("OSMI_GUEST_PURCHASE_RECOVERY_ENABLED") != "true" {
			return nil
		}
		return runGuestPurchaseCycle(ctx, email.NewGuestPurchaseDispatcher(pool, sender))
	})
}

func TestA5BuyerSupportWorkerProcess(t *testing.T) {
	runIsolatedEmailWorker(t, "osmidb_a56", "osmi-a56-isolated-v1", 32, func(ctx context.Context, pool *pgxpool.Pool, sender *email.SESClient) error {
		dispatcher := email.NewGuestPurchaseDispatcher(pool, sender)
		if os.Getenv("OSMI_BUYER_SUPPORT_ENABLED") == "true" {
			dispatcher.EnableBuyerSupport()
		}
		return runGuestPurchaseCycle(ctx, dispatcher)
	})
}

func expectedWorkerFixture(db, marker string, version int) (string, string, int) {
	address, err := url.Parse(os.Getenv("OSMI_TEST_DATABASE_URL"))
	if err == nil && address.Path == "/osmidb_a56" {
		return "osmidb_a56", "osmi-a56-isolated-v1", 32
	}
	return db, marker, version
}

func runIsolatedEmailWorker(t *testing.T, db, guard string, schema int, run func(context.Context, *pgxpool.Pool, *email.SESClient) error) {
	t.Helper()
	endpoint := os.Getenv("OSMI_A5_WORKER_SES_ENDPOINT")
	if endpoint == "" {
		t.Skip("isolated Worker subprocess")
	}
	dest, err := url.Parse(endpoint)
	if err != nil || dest.Scheme != "http" || dest.Hostname() != "127.0.0.1" || dest.Port() == "" || dest.User != nil {
		t.Fatal("refusing non-loopback SES fixture")
	}
	cfg, err := pgxpool.ParseConfig(os.Getenv("OSMI_TEST_DATABASE_URL"))
	if err != nil || cfg.ConnConfig.Host != "127.0.0.1" || cfg.ConnConfig.Port != 55440 ||
		cfg.ConnConfig.User != "osmi" || cfg.ConnConfig.Database != db {
		t.Fatal("refusing non-isolated database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var marker string
	var version int
	var dirty bool
	err = pool.QueryRow(ctx, `SELECT (SELECT marker FROM public.osmi_checkin_test_guard LIMIT 1),
		version,dirty FROM public.schema_migrations LIMIT 1`).Scan(&marker, &version, &dirty)
	if err != nil || marker != guard || version != schema || dirty {
		t.Fatal("isolated database guard mismatch")
	}
	client := newSingleAttemptSESClient(aws.Config{
		Region: "us-east-1", BaseEndpoint: aws.String(endpoint),
		Credentials: credentials.NewStaticCredentialsProvider("synthetic-worker", "synthetic-only", ""),
		HTTPClient: &http.Client{
			Transport:     &http.Transport{},
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		},
	})
	sender := email.NewSESAPIClient(client)
	if err := sender.ValidateConfig(); err != nil {
		t.Fatal("invalid synthetic sender")
	}
	if err := run(ctx, pool, sender); err != nil {
		t.Fatalf("isolated Worker cycle failed: %v", err)
	}
}
