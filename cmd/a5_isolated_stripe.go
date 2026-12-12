//go:build a5_isolated_stripe

package main

import (
	"net/url"
	"os"

	"github.com/stripe/stripe-go/v83"
)

// This file is excluded from ordinary builds. The explicit build tag must
// never be used for a release image. Refuse to start outside the guarded
// loopback database even when the test tag is selected accidentally.
func init() {
	database, err := url.Parse(os.Getenv("DATABASE_URL"))
	if err != nil || database.Scheme != "postgres" || database.Hostname() != "127.0.0.1" ||
		database.Port() != "55440" || database.Path != "/osmidb_test" ||
		database.User == nil || database.User.Username() != "osmi" || database.RawQuery != "sslmode=disable" {
		panic("A5 isolated Stripe build requires the guarded local database")
	}
	if _, hasPassword := database.User.Password(); hasPassword {
		panic("A5 isolated Stripe build forbids database credentials")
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
