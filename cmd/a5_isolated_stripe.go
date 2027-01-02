//go:build a5_isolated_stripe

package main

import (
	"context"
	"net/url"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stripe/stripe-go/v83"
)

// This file is excluded from ordinary builds. The explicit build tag must
// never be used for a release image. Refuse to start outside the guarded
// loopback database even when the test tag is selected accidentally.
func init() {
	database, err := url.Parse(os.Getenv("DATABASE_URL"))
	organizerLab := err == nil && database != nil && database.Port() == "55446" && database.Path == "/osmidb_a56" &&
		database.User != nil && database.User.Username() == "osmi_server_app"
	if err != nil || database.Scheme != "postgres" || database.Hostname() != "127.0.0.1" ||
		(!organizerLab && database.Port() != "55440") || (database.Path != "/osmidb_test" && database.Path != "/osmidb_a54" && database.Path != "/osmidb_a56") ||
		database.User == nil || (!organizerLab && database.User.Username() != "osmi") || database.RawQuery != "sslmode=disable" {
		panic("A5 isolated Stripe build requires the guarded local database")
	}
	if _, hasPassword := database.User.Password(); hasPassword {
		panic("A5 isolated Stripe build forbids database credentials")
	}
	{
		schema := map[string]struct {
			version int
			marker  string
		}{
			"/osmidb_test": {29, "osmi-checkin-isolated-v1"},
			"/osmidb_a54":  {30, "osmi-a54-isolated-v1"},
			"/osmidb_a56":  {32, "osmi-a56-isolated-v1"},
		}[database.Path]
		version, expected := schema.version, schema.marker
		if organizerLab {
			version, expected = 33, "osmi-a5-organizer-lab-v1"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, err := pgx.Connect(ctx, database.String())
		if err != nil {
			panic("A5 isolated Stripe database unavailable")
		}
		defer conn.Close(ctx)
		var marker string
		err = conn.QueryRow(ctx, `SELECT marker FROM public.osmi_checkin_test_guard
		  WHERE EXISTS(SELECT 1 FROM public.schema_migrations WHERE version=$1 AND NOT dirty)`, version).Scan(&marker)
		if err != nil || marker != expected {
			panic("A5 isolated Stripe build requires the dedicated database marker and version")
		}
	}
	fakeURL := os.Getenv("OSMI_A5_FAKE_STRIPE_URL")
	provider, err := url.Parse(fakeURL)
	if err != nil || provider.Scheme != "http" || provider.Hostname() != "127.0.0.1" ||
		provider.Port() == "" || provider.User != nil || provider.RawQuery != "" ||
		provider.Path != "" && provider.Path != "/" {
		panic("A5 isolated Stripe build requires a loopback fake provider")
	}
	stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{URL: &fakeURL}))
}
