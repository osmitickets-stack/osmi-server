package services

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

var errCheckoutOrganizerUnavailable = errors.New("checkout organizer is unavailable")

// The caller already holds the order lock. Keep shared locks on its events
// and organizers until checkout commits, so a state change cannot race the
// check and an intent creation or replay.
func requireActiveOrderOrganizers(ctx context.Context, tx pgx.Tx, orderID int64) error {
	rows, err := tx.Query(ctx, `
		SELECT COALESCE(o.is_active, false)
		FROM ticketing.events e
		JOIN ticketing.organizers o ON o.id = e.organizer_id
		WHERE e.id IN (SELECT event_id FROM ticketing.tickets WHERE order_id = $1)
		ORDER BY o.id, e.id
		FOR SHARE OF e, o
	`, orderID)
	if err != nil {
		return fmt.Errorf("check checkout organizers: %w", err)
	}
	defer rows.Close()

	found := false
	for rows.Next() {
		var active bool
		if err := rows.Scan(&active); err != nil {
			return fmt.Errorf("read checkout organizer: %w", err)
		}
		if !active {
			return errCheckoutOrganizerUnavailable
		}
		found = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("check checkout organizers: %w", err)
	}
	if !found {
		return errCheckoutOrganizerUnavailable
	}
	return nil
}
