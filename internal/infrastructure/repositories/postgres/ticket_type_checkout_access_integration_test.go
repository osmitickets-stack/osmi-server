package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Uses only the guarded local PostgreSQL 18 test database. Every fixture is
// created inside one transaction and rolled back after the assertions.
func TestPublicCheckoutOnlyReservesSellableTickets(t *testing.T) {
	pool := a5RegistrationTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	key := uuid.NewString()
	var orgID, eventID, ticketTypeID int64
	if err := tx.QueryRow(ctx, `WITH owner AS (
		INSERT INTO auth.users(email,password_hash,full_name,is_active,email_verified)
		VALUES ($2,'fixture-disabled','A5 isolated owner',true,true) RETURNING id
	)
	INSERT INTO ticketing.organizers(name,slug,contact_email,user_id,is_active,approval_status,is_verified,verification_status)
	SELECT 'A5 isolated organizer',$1,$2,id,true,'approved',true,'verified' FROM owner RETURNING id`, "a5-"+key, "a5-"+key+"@example.invalid").Scan(&orgID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO ticketing.events(organizer_id,slug,name,starts_at,ends_at,status,visibility)
		VALUES ($1,$2,'A5 isolated event',now()+interval '30 days',now()+interval '31 days','published','public') RETURNING id`, orgID, "a5-"+key).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO ticketing.ticket_types(event_id,name,base_price,total_quantity,sale_starts_at)
		VALUES ($1,'A5 isolated ticket',10,10,now()-interval '1 hour') RETURNING id`, eventID).Scan(&ticketTypeID); err != nil {
		t.Fatal(err)
	}
	repo := NewTicketTypeRepository(pool)
	if err := repo.ReserveTicketWithLock(ctx, tx, ticketTypeID, 1); err != nil {
		t.Fatalf("valid checkout rejected: %v", err)
	}
	for _, tc := range []struct {
		name, query string
		qty         int
	}{
		{"hidden type", `UPDATE ticketing.ticket_types SET is_hidden=true WHERE id=$1`, 1},
		{"inactive type", `UPDATE ticketing.ticket_types SET is_active=false WHERE id=$1`, 1},
		{"sale not started", `UPDATE ticketing.ticket_types SET sale_starts_at=now()+interval '1 hour' WHERE id=$1`, 1},
		{"above limit", `UPDATE ticketing.ticket_types SET max_per_order=1 WHERE id=$1`, 2},
		{"draft event", `UPDATE ticketing.events SET status='draft' WHERE id=$1`, 1},
		{"private event", `UPDATE ticketing.events SET visibility='private' WHERE id=$1`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tx.Exec(ctx, `UPDATE ticketing.ticket_types SET is_hidden=false,is_active=true,sale_starts_at=now()-interval '1 hour',max_per_order=10 WHERE id=$1`, ticketTypeID); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, `UPDATE ticketing.events SET status='published',visibility='public' WHERE id=$1`, eventID); err != nil {
				t.Fatal(err)
			}
			target := ticketTypeID
			if tc.name == "draft event" || tc.name == "private event" {
				target = eventID
			}
			if _, err := tx.Exec(ctx, tc.query, target); err != nil {
				t.Fatal(err)
			}
			if err := repo.ReserveTicketWithLock(ctx, tx, ticketTypeID, tc.qty); err == nil {
				t.Fatal("unavailable ticket was reserved")
			}
		})
	}
}
