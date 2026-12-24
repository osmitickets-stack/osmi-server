package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"

	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
)

func TestCheckoutProofHashPersistsWithoutRawToken(t *testing.T) {
	pool := a5RegistrationTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	proof := "isolated-test-proof-never-send-to-stripe-000000000000"
	hash := sha256.Sum256([]byte(proof))
	storedHash := hex.EncodeToString(hash[:])
	order := &entities.Order{
		CustomerEmail: "checkout-" + storedHash[:12] + "@example.invalid",
		Subtotal:      10, TotalAmount: 10, Currency: "MXN", Status: "pending", OrderType: "ticket",
		Metadata: map[string]interface{}{
			"checkout_proof_sha256":     storedHash,
			"checkout_proof_expires_at": time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		},
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	repo := NewOrderRepository(pool)
	if err := repo.CreateTx(ctx, tx, order); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_, _ = pool.Exec(cleanup, `DELETE FROM billing.orders WHERE id=$1`, order.ID)
	})
	loaded, err := repo.GetByPublicID(ctx, order.PublicID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Metadata["checkout_proof_sha256"] != storedHash {
		t.Fatal("checkout proof hash not loaded")
	}
	if _, ok := loaded.Metadata["checkout_proof_expires_at"].(string); !ok {
		t.Fatal("checkout proof expiry not loaded")
	}
	var rawStored bool
	if err := pool.QueryRow(ctx, `SELECT metadata::text LIKE '%' || $2 || '%' FROM billing.orders WHERE id=$1`, order.ID, proof).Scan(&rawStored); err != nil {
		t.Fatal(err)
	}
	if rawStored {
		t.Fatal("raw checkout proof was persisted")
	}
}
