package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestPublicEventListingExcludesDraftAndPrivate(t *testing.T) {
	pool := a5RegistrationTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key := uuid.NewString()
	var orgID int64
	var orgPublicID string
	if err := pool.QueryRow(ctx, `INSERT INTO ticketing.organizers(name,slug,contact_email)
		VALUES ('A5 isolated organizer',$1,$2) RETURNING id,public_uuid::text`,
		"a5-visibility-"+key, "a5-"+key+"@example.invalid").Scan(&orgID, &orgPublicID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		clean, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_, _ = pool.Exec(clean, `DELETE FROM ticketing.events WHERE organizer_id=$1`, orgID)
		_, _ = pool.Exec(clean, `DELETE FROM ticketing.organizers WHERE id=$1`, orgID)
	})
	for _, item := range []struct{ status, visibility string }{
		{"published", "public"}, {"draft", "public"}, {"published", "private"},
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO ticketing.events(organizer_id,slug,name,starts_at,ends_at,status,visibility)
			VALUES ($1,$2,$3,now()+interval '1 day',now()+interval '2 days',$4,$5)`, orgID,
			"a5-"+uuid.NewString(), "A5 visibility "+key, item.status, item.visibility); err != nil {
			t.Fatal(err)
		}
	}
	repo := NewEventRepository(pool)
	public, total, err := repo.List(ctx, map[string]interface{}{"public_only": true, "name": "A5 visibility " + key}, 20, 0)
	if err != nil || total != 1 || len(public) != 1 || public[0].Status != "published" || public[0].Visibility != "public" {
		t.Fatalf("public listing exposed private event: total=%d count=%d err=%v", total, len(public), err)
	}
	managed, total, err := repo.List(ctx, map[string]interface{}{"organizer_id": orgPublicID, "name": "A5 visibility " + key}, 20, 0)
	if err != nil || total != 3 || len(managed) != 3 {
		t.Fatalf("manager listing lost own events: total=%d count=%d err=%v", total, len(managed), err)
	}
}
