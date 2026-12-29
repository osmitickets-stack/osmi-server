package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

func a5RegistrationTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("OSMI_A5_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("isolated A5 PostgreSQL URL is not configured")
	}
	config, err := pgxpool.ParseConfig(url)
	if err != nil || config.ConnConfig.Host != "127.0.0.1" ||
		(config.ConnConfig.Port != 55439 && config.ConnConfig.Port != 55440) ||
		(config.ConnConfig.Database != "osmidb_test" && config.ConnConfig.Database != "osmidb_a56") ||
		config.ConnConfig.User != "osmi" ||
		(config.ConnConfig.Database == "osmidb_a56" && (config.ConnConfig.Port != 55440 || config.ConnConfig.Password != "")) {
		t.Fatal("refusing non-isolated A5 database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var marker, indexName string
	expectedMarker := "osmi-a5-isolated-20261206"
	const registrationIndex = `(SELECT indexname FROM pg_indexes WHERE schemaname='crm' AND indexname='customers_registered_email_key')`
	query := `SELECT marker,` + registrationIndex + ` FROM public.osmi_a5_isolated_guard LIMIT 1`
	if config.ConnConfig.Database == "osmidb_a56" {
		expectedMarker = "osmi-a56-isolated-v1"
		query = `SELECT marker,` + registrationIndex + ` FROM public.osmi_checkin_test_guard
		  WHERE EXISTS(SELECT 1 FROM public.schema_migrations WHERE version=32 AND NOT dirty) LIMIT 1`
	}
	err = pool.QueryRow(ctx, query).Scan(&marker, &indexName)
	if err != nil || marker != expectedMarker || indexName != "customers_registered_email_key" {
		t.Fatal("refusing A5 database without isolated guard and migration 17")
	}
	return pool
}

func a5UserAndCustomer(email, name string) (*entities.User, *entities.Customer) {
	now := time.Now()
	user := &entities.User{
		Email: email, PasswordHash: "test-only-hash", IsActive: true,
		PreferredLanguage: "es", PreferredCurrency: "MXN", Timezone: "UTC",
		CreatedAt: now, UpdatedAt: now,
	}
	user.SetRole("customer")
	customer := &entities.Customer{Email: email, FullName: name, IsActive: true, CreatedAt: now, UpdatedAt: now}
	return user, customer
}

func TestCustomerRegistrationAtomicAndGuestHistoryIsSeparate(t *testing.T) {
	pool := a5RegistrationTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	repo := NewUserRepository(pool)

	// A customer insert failure must roll back the user inserted just before it.
	failedEmail := fmt.Sprintf("a5-failed-%s@example.invalid", uuid.NewString())
	badUser, badCustomer := a5UserAndCustomer(failedEmail, strings.Repeat("x", 256))
	if err := repo.CreateCustomerAccount(ctx, badUser, badCustomer); err == nil {
		t.Fatal("oversized customer name unexpectedly succeeded")
	}
	var userCount, customerCount int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM auth.users WHERE email=$1),
		(SELECT count(*) FROM crm.customers WHERE email=$1)`, failedEmail).Scan(&userCount, &customerCount); err != nil || userCount != 0 || customerCount != 0 {
		t.Fatalf("partial account after customer failure: users=%d customers=%d err=%v", userCount, customerCount, err)
	}

	// An old guest profile may share an email with a new registered account.
	// Registration must neither link nor mutate that guest profile.
	email := fmt.Sprintf("a5-guest-%s@example.invalid", uuid.NewString())
	var guestID int64
	if err := pool.QueryRow(ctx, `INSERT INTO crm.customers(full_name,email) VALUES ('Historical Guest',$1) RETURNING id`, email).Scan(&guestID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, _ = pool.Exec(cleanup, `DELETE FROM crm.customers WHERE email=$1`, email)
		_, _ = pool.Exec(cleanup, `DELETE FROM auth.users WHERE email=$1`, email)
	})
	user, customer := a5UserAndCustomer(email, "New Account")
	if err := repo.CreateCustomerAccount(ctx, user, customer); err != nil {
		t.Fatal(err)
	}
	var guestUserID *int64
	var guestName string
	if err := pool.QueryRow(ctx, `SELECT user_id, full_name FROM crm.customers WHERE id=$1`, guestID).Scan(&guestUserID, &guestName); err != nil || guestUserID != nil || guestName != "Historical Guest" {
		t.Fatalf("guest profile changed: linked=%v name=%q err=%v", guestUserID != nil, guestName, err)
	}
	var registeredUserID int64
	if err := pool.QueryRow(ctx, `SELECT user_id FROM crm.customers WHERE id=$1`, customer.ID).Scan(&registeredUserID); err != nil || registeredUserID != user.ID || user.IsStaff || user.IsSuperuser {
		t.Fatalf("registered profile or role invalid: linked=%d user=%d err=%v", registeredUserID, user.ID, err)
	}
	if _, err := NewCustomerRepository(pool).GetByEmail(ctx, email); !errors.Is(err, repository.ErrCustomerEmailAmbiguous) {
		t.Fatalf("email lookup must not select an arbitrary guest or account: %v", err)
	}
}
