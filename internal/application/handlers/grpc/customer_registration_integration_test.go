package grpc

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	pb "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	postgres "github.com/osmitickets-stack/osmi-server/internal/infrastructure/repositories/postgres"
	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestPublicCustomerRegistrationAndLoginIsolated(t *testing.T) {
	url := os.Getenv("OSMI_A5_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("isolated A5 PostgreSQL URL is not configured")
	}
	config, err := pgxpool.ParseConfig(url)
	if err != nil || config.ConnConfig.Host != "127.0.0.1" || (config.ConnConfig.Port != 55439 && config.ConnConfig.Port != 55440) ||
		config.ConnConfig.Database != "osmidb_test" || config.ConnConfig.User != "osmi" {
		t.Fatal("refusing non-isolated A5 database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var marker string
	if err := pool.QueryRow(ctx, `SELECT marker FROM public.osmi_a5_isolated_guard LIMIT 1`).Scan(&marker); err != nil || marker != "osmi-a5-isolated-20261206" {
		t.Fatal("refusing database without isolated A5 marker")
	}
	users := postgres.NewUserRepository(pool)
	handler := NewUserHandler(services.NewUserService(users, users, nil, security.NewPasswordHasher(), nil, nil), "unused-test-secret")
	password := "a5-isolated-only-password"
	for i := 0; i < 2; i++ {
		email := fmt.Sprintf("a5-registered-%d-%d@example.invalid", time.Now().UnixNano(), i)
		t.Cleanup(func() {
			cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
			defer done()
			_, _ = pool.Exec(cleanup, `DELETE FROM crm.customers WHERE email=$1`, email)
			_, _ = pool.Exec(cleanup, `DELETE FROM auth.users WHERE email=$1`, email)
		})
		response, err := handler.CreateUser(ctx, &pb.CreateUserRequest{
			Name: "Same Buyer Name", Email: email, Password: password, Role: "staff",
		})
		if err != nil || response.GetRole() != "customer" || response.GetName() != "Same Buyer Name" {
			t.Fatalf("public registration failed or escalated: response=%v err=%v", response, err)
		}
		var userID, profileUserID int64
		var isStaff, isSuperuser bool
		var tickets int
		err = pool.QueryRow(ctx, `
			SELECT u.id,c.user_id,u.is_staff,u.is_superuser,
			  (SELECT count(*) FROM ticketing.tickets WHERE customer_id=c.id)
			FROM auth.users u JOIN crm.customers c ON c.user_id=u.id WHERE u.email=$1
		`, email).Scan(&userID, &profileUserID, &isStaff, &isSuperuser, &tickets)
		if err != nil || userID != profileUserID || isStaff || isSuperuser || tickets != 0 {
			t.Fatalf("registered buyer has wrong profile, role or empty state: %v", err)
		}
		auth, err := services.NewUserService(users, users, nil, security.NewPasswordHasher(), nil, nil).Authenticate(ctx, email, password)
		if err != nil || auth.Role != "customer" || auth.PublicID != response.GetUserId() {
			t.Fatalf("new account could not sign in as customer: %v", err)
		}
		upperEmail := strings.ToUpper(email)
		authUpper, err := services.NewUserService(users, users, nil, security.NewPasswordHasher(), nil, nil).Authenticate(ctx, upperEmail, password)
		if err != nil || authUpper.PublicID != response.GetUserId() {
			t.Fatalf("email case variant could not sign in to the same account: %v", err)
		}
		duplicate, err := handler.CreateUser(ctx, &pb.CreateUserRequest{
			Name: "Same Buyer Name", Email: upperEmail, Password: password,
		})
		if duplicate != nil || status.Code(err) != codes.AlreadyExists {
			t.Fatalf("case variant created a second account: %v", err)
		}
	}
}
