package grpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/google/uuid"
	pb "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	osmicontext "github.com/osmitickets-stack/osmi-server/internal/context"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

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
		t.Fatalf("active admin access: %v", err)
	}
	user.IsActive = false
	if response, err = handler.GetUser(ctx, &pb.GetUserRequest{UserId: user.PublicID}); err == nil || response != nil {
		t.Fatal("inactive admin retained profile access")
	}
}

type registrationChallengeRepository struct {
	repository.UserRepository
	name, email            string
	hash                   []byte
	created                *entities.User
	customer               *entities.Customer
	existing, failCustomer bool
}

const syntheticRegistrationCode = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func (r *registrationChallengeRepository) CreateCustomerAccount(context.Context, *entities.User, *entities.Customer) error {
	return errors.New("direct registration must not be used by the public handler")
}

func (r *registrationChallengeRepository) StartCustomerRegistration(_ context.Context, email, name, _ string) (bool, error) {
	r.email = email
	r.name = name
	digest := sha256.Sum256([]byte(syntheticRegistrationCode))
	r.hash = bytes.Clone(digest[:])
	return true, nil
}
func (r *registrationChallengeRepository) CompleteCustomerRegistration(_ context.Context, email string, hash []byte) (*entities.User, error) {
	if email != r.email || !bytes.Equal(hash, r.hash) {
		return nil, repository.ErrRegistrationChallengeInvalid
	}
	if r.existing {
		return nil, nil
	}
	if r.failCustomer {
		return nil, errors.New("customer insert failed")
	}
	user := &entities.User{ID: 1, PublicID: uuid.NewString(), Email: email, IsActive: true, EmailVerified: true}
	user.SetRole("customer")
	r.created = user
	r.customer = &entities.Customer{UserID: &user.ID, Email: email, FullName: r.name}
	return user, nil
}

func registrationHandler(repo *registrationChallengeRepository) *UserHandler {
	service := services.NewUserService(repo, repo, nil, security.NewPasswordHasher(), nil, nil)
	return NewUserHandler(service, "unused-test-secret")
}

func TestPublicRegistrationRequiresProofAndCannotChoosePrivilegedRole(t *testing.T) {
	for _, requested := range []string{"", "customer", "staff", "admin"} {
		t.Run(requested, func(t *testing.T) {
			repo := &registrationChallengeRepository{}
			handler := registrationHandler(repo)
			started, err := handler.CreateUser(context.Background(), &pb.CreateUserRequest{
				Name: "Demo Buyer", Email: "demo@example.invalid", Password: "throwaway-test-password", Role: requested})
			if err != nil || started.GetStatus() != "verification_required" || started.GetUserId() != "" || repo.created != nil {
				t.Fatalf("registration exposed account before proof: %v", err)
			}
			verified, err := handler.ConfirmCustomerRegistration(context.Background(), &pb.ConfirmCustomerRegistrationRequest{Email: "demo@example.invalid", Code: syntheticRegistrationCode})
			if err != nil || verified.GetRole() != "customer" || repo.created == nil || repo.created.IsStaff || repo.created.IsSuperuser || repo.customer == nil {
				t.Fatalf("registration escalated role: %v", err)
			}
		})
	}
}

func TestPublicRegistrationGenericForExistingAddress(t *testing.T) {
	for _, existing := range []bool{false, true} {
		repo := &registrationChallengeRepository{existing: existing}
		handler := registrationHandler(repo)
		started, err := handler.CreateUser(context.Background(), &pb.CreateUserRequest{Name: "Demo Buyer", Email: "demo@example.invalid", Password: "throwaway-test-password"})
		if err != nil || started.GetStatus() != "verification_required" || started.GetUserId() != "" {
			t.Fatal("public start revealed mailbox existence")
		}
		if existing {
			verified, err := handler.ConfirmCustomerRegistration(context.Background(), &pb.ConfirmCustomerRegistrationRequest{Email: "demo@example.invalid", Code: syntheticRegistrationCode})
			if err != nil || verified.GetStatus() != "already_registered" || repo.created != nil {
				t.Fatal("existing account was replaced")
			}
		}
	}
}

func TestPublicRegistrationFailureIsPrivate(t *testing.T) {
	repo := &registrationChallengeRepository{failCustomer: true}
	handler := registrationHandler(repo)
	_, err := handler.CreateUser(context.Background(), &pb.CreateUserRequest{Name: "Demo Buyer", Email: "demo@example.invalid", Password: "throwaway-test-password"})
	if err != nil {
		t.Fatal(err)
	}
	response, err := handler.ConfirmCustomerRegistration(context.Background(), &pb.ConfirmCustomerRegistrationRequest{Email: "demo@example.invalid", Code: syntheticRegistrationCode})
	if response != nil || status.Code(err) != codes.Internal || status.Convert(err).Message() != "registration unavailable" || repo.created != nil {
		t.Fatal("profile failure leaked details or created partial account")
	}
}

func TestPublicRegistrationRejectsInvalidCode(t *testing.T) {
	repo := &registrationChallengeRepository{}
	handler := registrationHandler(repo)
	_, err := handler.CreateUser(context.Background(), &pb.CreateUserRequest{Name: "Demo Buyer", Email: "demo@example.invalid", Password: "throwaway-test-password"})
	if err != nil {
		t.Fatal(err)
	}
	bad := sha256.Sum256([]byte("incorrect"))
	if bytes.Equal(repo.hash, bad[:]) {
		t.Fatal("unexpected test collision")
	}
	response, err := handler.ConfirmCustomerRegistration(context.Background(), &pb.ConfirmCustomerRegistrationRequest{Email: "demo@example.invalid", Code: "x" + string(bytes.Repeat([]byte{'a'}, 42))})
	if response != nil || status.Code(err) != codes.FailedPrecondition || repo.created != nil {
		t.Fatal("invalid proof created account")
	}
}
