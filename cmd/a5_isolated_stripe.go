//go:build a5_isolated_stripe

package main

import (
	"os"
	"strings"

	"github.com/stripe/stripe-go/v83"
)

// This file is excluded from ordinary builds. The explicit build tag must
// never be used for a release image. Refuse to start outside the guarded
// loopback database even when the test tag is selected accidentally.
func init() {
	if !strings.HasPrefix(os.Getenv("DATABASE_URL"), "postgres://osmi@127.0.0.1:55440/osmidb_test?") {
		panic("A5 isolated Stripe build requires the guarded local database")
	}
	url := os.Getenv("OSMI_A5_FAKE_STRIPE_URL")
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		panic("A5 isolated Stripe build requires a loopback fake provider")
	}
	stripe.SetBackend(stripe.APIBackend, stripe.GetBackendWithConfig(stripe.APIBackend, &stripe.BackendConfig{URL: &url}))
}
