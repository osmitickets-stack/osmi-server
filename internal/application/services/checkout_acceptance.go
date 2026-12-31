package services

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
)

var ErrCheckoutAcceptanceRequired = errors.New("checkout policy acceptance is required")
var checkoutPolicyVersion = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// Lock the published version until the order and its acceptance commit together.
func requirePublishedCheckoutPolicy(ctx context.Context, tx pgx.Tx, version string) error {
	var publishedVersion string
	err := tx.QueryRow(ctx, `SELECT version FROM billing.checkout_policy_versions
		WHERE version=$1 AND published_at<=statement_timestamp() AND retired_at IS NULL
		FOR SHARE`, version).Scan(&publishedVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCheckoutAcceptanceRequired
	}
	if err != nil {
		return fmt.Errorf("load published checkout policy: %w", err)
	}
	return nil
}

func requireSavedCheckoutAcceptance(ctx context.Context, tx pgx.Tx, orderID int64, expectedVersion string) error {
	var savedVersion string
	err := tx.QueryRow(ctx, `SELECT policy_version FROM billing.checkout_acceptances WHERE order_id=$1`, orderID).Scan(&savedVersion)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && expectedVersion != "" && savedVersion != expectedVersion) {
		return ErrCheckoutAcceptanceRequired
	}
	if err != nil {
		return fmt.Errorf("load saved checkout acceptance: %w", err)
	}
	return nil
}
