package grpc

import (
	"context"
	"errors"
	"testing"

	pb "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	osmicontext "github.com/osmitickets-stack/osmi-server/internal/context"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type registrationUserRepository struct {
	repository.UserRepository
	created      *entities.User
	customer     *entities.Customer
	failCustomer bool
}

type inactiveAdminRepository struct {
	repository.UserRepository
	user *entities.User
}

func (r *inactiveAdminRepository) GetByPublicID(_ context.Context, id string) (*entities.User, error) {
	if id != r.user.PublicID {
		return nil, repository.ErrUserNotFound
	}
	return r.user, nil
}

func TestGetUserChecksCurrentActiveStatus(t *testing.T) {
	user := &entities.User{ID: 1, PublicID: "11111111-1111-4111-8111-111111111111", IsSuperuser: true, IsActive: true}
	repo := &inactiveAdminRepository{user: user}
	service := services.NewUserService(repo, nil, nil, nil, nil, nil)
	handler := NewUserHandler(service, "unused-test-secret")
	handler.SetBuyerAuthorization(services.NewBuyerAuthorizationService(repo, nil))
	ctx := osmicontext.WithUserID(context.Background(), user.PublicID)
	response, err := handler.GetUser(ctx, &pb.GetUserRequest{UserId: user.PublicID})
	if err != nil || response.GetStatus() != "active" || response.GetRole() != "admin" {
		t.Fatalf("active admin not reported correctly: response=%v err=%v", response, err)
	}
	user.IsActive = false
	if response, err := handler.GetUser(ctx, &pb.GetUserRequest{UserId: user.PublicID}); err == nil || response != nil {
		t.Fatal("inactive admin retained profile access")
	}
}

func (r *registrationUserRepository) GetByEmail(context.Context, string) (*entities.User, error) {
	return nil, repository.ErrUserNotFound
}

func (r *registrationUserRepository) CreateCustomerAccount(_ context.Context, user *entities.User, customer *entities.Customer) error {
	if r.failCustomer {
		return errors.New("customer insert failed")
	}
	user.ID = 1
	customer.UserID = &user.ID
	r.created = user
	r.customer = customer
	return nil
}

func TestPublicRegistrationCannotChoosePrivilegedRole(t *testing.T) {
	for _, requested := range []string{"", "customer", "staff", "admin"} {
		t.Run(requested, func(t *testing.T) {
			users := &registrationUserRepository{}
			service := services.NewUserService(users, users, nil, security.NewPasswordHasher(), nil, nil)
			handler := NewUserHandler(service, "unused-test-secret")
			response, err := handler.CreateUser(context.Background(), &pb.CreateUserRequest{
				Name: "Demo User", Email: "demo@example.invalid", Password: "throwaway-test-password", Role: requested,
			})
			if err != nil {
				t.Fatal(err)
			}
			if users.created == nil || users.created.IsStaff || users.created.IsSuperuser || response.GetRole() != "customer" ||
				users.customer == nil || users.customer.UserID == nil || *users.customer.UserID != users.created.ID {
				t.Fatalf("public registration granted role %q", requested)
			}
		})
	}
}

func TestPublicRegistrationFailsClosedWhenCustomerProfileFails(t *testing.T) {
	users := &registrationUserRepository{failCustomer: true}
	service := services.NewUserService(users, users, nil, security.NewPasswordHasher(), nil, nil)
	handler := NewUserHandler(service, "unused-test-secret")
	response, err := handler.CreateUser(context.Background(), &pb.CreateUserRequest{
		Name: "Demo User", Email: "demo@example.invalid", Password: "throwaway-test-password",
	})
	if err == nil || response != nil || users.created != nil || users.customer != nil {
		t.Fatal("registration reported success or retained a partial account")
	}
	if status.Code(err) != codes.Internal || status.Convert(err).Message() != "could not create account" {
		t.Fatal("registration exposed a database error to the public API")
	}
}

func TestPublicRegistrationUsesDistinctInternalUsernames(t *testing.T) {
	var usernames []string
	for _, email := range []string{"first@example.invalid", "second@example.invalid"} {
		users := &registrationUserRepository{}
		service := services.NewUserService(users, users, nil, security.NewPasswordHasher(), nil, nil)
		handler := NewUserHandler(service, "unused-test-secret")
		response, err := handler.CreateUser(context.Background(), &pb.CreateUserRequest{
			Name: "Same Buyer Name", Email: email, Password: "throwaway-test-password",
		})
		if err != nil {
			t.Fatal(err)
		}
		if response.GetName() != "Same Buyer Name" || users.created.Username == nil {
			t.Fatal("buyer display name was lost")
		}
		usernames = append(usernames, *users.created.Username)
	}
	if usernames[0] == usernames[1] {
		t.Fatal("equal display names generated duplicate usernames")
	}
}
