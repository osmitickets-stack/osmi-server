package grpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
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
	if err != nil || config.ConnConfig.Host != "127.0.0.1" || config.ConnConfig.Port != 55440 ||
		(config.ConnConfig.Database != "osmidb_test" && config.ConnConfig.Database != "osmidb_a56") || config.ConnConfig.User != "osmi" ||
		(config.ConnConfig.Database == "osmidb_a56" && config.ConnConfig.Password != "") {
		t.Fatal("refusing non-isolated A5 database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	expectedMarker, expectedVersion := "osmi-checkin-isolated-v1", 29
	if config.ConnConfig.Database == "osmidb_a56" {
		expectedMarker, expectedVersion = "osmi-a56-isolated-v1", 32
	}
	var marker string
	if err := pool.QueryRow(ctx, `SELECT marker FROM public.osmi_checkin_test_guard LIMIT 1`).Scan(&marker); err != nil || marker != expectedMarker {
		t.Fatal("refusing database without isolated A5 marker")
	}
	var version int
	var dirty bool
	if err := pool.QueryRow(ctx, `SELECT version,dirty FROM public.schema_migrations LIMIT 1`).Scan(&version, &dirty); err != nil || version != expectedVersion || dirty {
		t.Fatal("isolated migration not ready")
	}
	users := postgres.NewUserRepository(pool)
	service := services.NewUserService(users, users, nil, security.NewPasswordHasher(), nil, nil)
	handler := NewUserHandler(service, "unused-test-secret")
	code := syntheticRegistrationCode
	codeHash := sha256.Sum256([]byte(code))
	prepareCode := func(email string) {
		t.Helper()
		tag, err := pool.Exec(ctx, `UPDATE auth.customer_registration_challenges SET challenge_hash=$2,delivery_status='accepted' WHERE email=$1 AND delivery_status='pending'`, email, codeHash[:])
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("synthetic code fixture failed: %v", err)
		}
	}
	password := "a5-isolated-only-password"
	for i, role := range []string{"staff", "admin"} {
		email := fmt.Sprintf("a5-registered-%d-%d@example.invalid", time.Now().UnixNano(), i)
		hash := sha256.Sum256([]byte(email))
		t.Cleanup(func() {
			cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
			defer done()
			_, _ = pool.Exec(cleanup, `DELETE FROM crm.customers WHERE email=$1`, email)
			_, _ = pool.Exec(cleanup, `DELETE FROM auth.users WHERE email=$1`, email)
			_, _ = pool.Exec(cleanup, `DELETE FROM auth.customer_registration_challenges WHERE email=$1`, email)
			_, _ = pool.Exec(cleanup, `DELETE FROM auth.customer_registration_send_attempts WHERE recipient_sha256=$1`, hex.EncodeToString(hash[:]))
		})
		var guestID int64
		if err := pool.QueryRow(ctx, `INSERT INTO crm.customers(full_name,email) VALUES ('Same Buyer Name',$1) RETURNING id`, email).Scan(&guestID); err != nil {
			t.Fatal(err)
		}
		response, err := handler.CreateUser(ctx, &pb.CreateUserRequest{
			Name: "Same Buyer Name", Email: email, Password: password, Role: role,
		})
		if err != nil || response.GetStatus() != "verification_required" || response.GetUserId() != "" {
			t.Fatalf("public registration failed or escalated: response=%v err=%v", response, err)
		}
		if _, err = service.Authenticate(ctx, email, password); err == nil {
			t.Fatal("unverified address could log in")
		}
		prepareCode(email)
		response, err = handler.ConfirmCustomerRegistration(ctx, &pb.ConfirmCustomerRegistrationRequest{Email: email, Code: code})
		if err != nil || response.GetRole() != "customer" || response.GetName() != "Same Buyer Name" {
			t.Fatalf("confirmed registration failed: %v", err)
		}
		if replay, err := handler.ConfirmCustomerRegistration(ctx, &pb.ConfirmCustomerRegistrationRequest{Email: email, Code: code}); replay != nil || status.Code(err) != codes.FailedPrecondition {
			t.Fatal("used code was accepted again")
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
		var stillGuest bool
		if err := pool.QueryRow(ctx, `SELECT user_id IS NULL FROM crm.customers WHERE id=$1`, guestID).Scan(&stillGuest); err != nil || !stillGuest {
			t.Fatal("registration reassigned a guest profile")
		}
		login, err := handler.Login(ctx, &pb.LoginRequest{Email: email, Password: password})
		if err != nil {
			t.Fatal(err)
		}
		claims := jwt.MapClaims{}
		_, err = jwt.ParseWithClaims(login.GetToken(), claims, func(*jwt.Token) (any, error) {
			return []byte("unused-test-secret"), nil
		}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
		if err != nil || claims["role"] != "customer" || claims["is_staff"] != false || claims["is_superuser"] != false || claims["user_id"] != response.GetUserId() {
			t.Fatal("login did not issue the persisted customer identity")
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
		if err != nil || duplicate.GetStatus() != "verification_required" || duplicate.GetUserId() != "" {
			t.Fatalf("case variant revealed existing account: %v", err)
		}
		prepareCode(email)
		duplicate, err = handler.ConfirmCustomerRegistration(ctx, &pb.ConfirmCustomerRegistrationRequest{Email: upperEmail, Code: code})
		if err != nil || duplicate.GetStatus() != "already_registered" {
			t.Fatalf("verified duplicate changed account: %v", err)
		}
		if got := func() int {
			var count int
			_ = pool.QueryRow(ctx, `SELECT count(*) FROM auth.users WHERE lower(email::text)=$1`, email).Scan(&count)
			return count
		}(); got != 1 {
			t.Fatalf("case variant created %d accounts", got)
		}
	}
	for _, mode := range []string{"expired", "concurrent", "guess_limit", "profile_write_rollback"} {
		t.Run(mode, func(t *testing.T) {
			email := fmt.Sprintf("a5-%s-%d@example.invalid", mode, time.Now().UnixNano())
			hash := sha256.Sum256([]byte(email))
			t.Cleanup(func() {
				cleanup, done := context.WithTimeout(context.Background(), 10*time.Second)
				defer done()
				_, _ = pool.Exec(cleanup, `DELETE FROM crm.customers WHERE email=$1`, email)
				_, _ = pool.Exec(cleanup, `DELETE FROM auth.users WHERE email=$1`, email)
				_, _ = pool.Exec(cleanup, `DELETE FROM auth.customer_registration_challenges WHERE email=$1`, email)
				_, _ = pool.Exec(cleanup, `DELETE FROM auth.customer_registration_send_attempts WHERE recipient_sha256=$1`, hex.EncodeToString(hash[:]))
			})
			if _, err := handler.CreateUser(ctx, &pb.CreateUserRequest{Name: "Synthetic Buyer", Email: email, Password: password}); err != nil {
				t.Fatal(err)
			}
			prepareCode(email)
			switch mode {
			case "profile_write_rollback":
				// Force the registered-profile index to reject the profile insert
				// after the new auth user was inserted in the same transaction.
				blocker := "blocker-" + email
				var blockerID int64
				if err := pool.QueryRow(ctx, `INSERT INTO auth.users(email,password_hash) VALUES ($1,'isolated-fixture') RETURNING id`, blocker).Scan(&blockerID); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					_, _ = pool.Exec(context.Background(), `DELETE FROM crm.customers WHERE user_id=$1`, blockerID)
					_, _ = pool.Exec(context.Background(), `DELETE FROM auth.users WHERE id=$1`, blockerID)
				})
				if _, err := pool.Exec(ctx, `INSERT INTO crm.customers(user_id,full_name,email) VALUES ($1,'Synthetic Conflict',$2)`, blockerID, email); err != nil {
					t.Fatal(err)
				}
				if response, err := handler.ConfirmCustomerRegistration(ctx, &pb.ConfirmCustomerRegistrationRequest{Email: email, Code: code}); err == nil || response != nil {
					t.Fatal("registration succeeded without a writable customer profile")
				}
				var unchanged bool
				if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM crm.customers WHERE user_id=$1 AND email=$2)`, blockerID, email).Scan(&unchanged); err != nil || !unchanged {
					t.Fatal("failed registration modified the existing profile")
				}
			case "expired":
				if _, err := pool.Exec(ctx, `UPDATE auth.customer_registration_challenges SET expires_at=now()-interval '1 second' WHERE email=$1`, email); err != nil {
					t.Fatal(err)
				}
				if _, err := handler.ConfirmCustomerRegistration(ctx, &pb.ConfirmCustomerRegistrationRequest{Email: email, Code: code}); status.Code(err) != codes.FailedPrecondition {
					t.Fatal("expired code created account")
				}
			case "guess_limit":
				for i := 0; i < 5; i++ {
					if _, err := handler.ConfirmCustomerRegistration(ctx, &pb.ConfirmCustomerRegistrationRequest{Email: email, Code: strings.Repeat("x", 43)}); status.Code(err) != codes.FailedPrecondition {
						t.Fatal("wrong code accepted")
					}
				}
				if _, err := handler.ConfirmCustomerRegistration(ctx, &pb.ConfirmCustomerRegistrationRequest{Email: email, Code: code}); status.Code(err) != codes.FailedPrecondition {
					t.Fatal("code accepted after five wrong tries")
				}
			case "concurrent":
				var wg sync.WaitGroup
				results := make(chan bool, 2)
				for i := 0; i < 2; i++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						response, err := handler.ConfirmCustomerRegistration(context.Background(), &pb.ConfirmCustomerRegistrationRequest{Email: email, Code: code})
						results <- (err == nil && response.GetRole() == "customer")
					}()
				}
				wg.Wait()
				close(results)
				success := 0
				for ok := range results {
					if ok {
						success++
					}
				}
				if success != 1 {
					t.Fatalf("concurrent confirmations succeeded %d times", success)
				}
			}
			var accounts int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM auth.users WHERE email=$1`, email).Scan(&accounts); err != nil {
				t.Fatal(err)
			}
			want := 0
			if mode == "concurrent" {
				want = 1
			}
			if accounts != want {
				t.Fatalf("account count %d, wanted %d", accounts, want)
			}
		})
	}
}
