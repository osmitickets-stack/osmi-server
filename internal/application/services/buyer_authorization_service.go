package services

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	osmicontext "github.com/osmitickets-stack/osmi-server/internal/context"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

var (
	ErrBuyerAuthenticationRequired = errors.New("authenticated active user is required")
	ErrBuyerAccessDenied           = errors.New("buyer access denied")
)

// BuyerAuthorizationService resolves roles and ownership from current database
// records. A signed token identifies the actor, but its role and an email match
// are never treated as proof of ticket or customer ownership.
type BuyerAuthorizationService struct {
	users      repository.UserRepository
	customers  repository.CustomerRepository
	events     repository.EventRepository
	organizers repository.OrganizerRepository
	orders     repository.OrderRepository
}

func NewBuyerAuthorizationService(users repository.UserRepository, customers repository.CustomerRepository) *BuyerAuthorizationService {
	return &BuyerAuthorizationService{users: users, customers: customers}
}

func (s *BuyerAuthorizationService) SetEventManagementRepos(events repository.EventRepository, organizers repository.OrganizerRepository) {
	s.events = events
	s.organizers = organizers
}

func (s *BuyerAuthorizationService) SetOrderRepo(orders repository.OrderRepository) {
	s.orders = orders
}

// A linked order belongs to the current active account, including historical
// orders created before checkout proofs existed. A guest order has no account
// owner and therefore requires the private, unexpired possession proof.
func (s *BuyerAuthorizationService) RequireOrderAccess(ctx context.Context, orderPublicID, checkoutProof string) error {
	if s == nil || s.orders == nil || orderPublicID == "" {
		return ErrBuyerAccessDenied
	}
	order, err := s.orders.FindByPublicID(ctx, orderPublicID)
	if errors.Is(err, repository.ErrOrderNotFound) {
		return ErrBuyerAccessDenied
	}
	if err != nil {
		return fmt.Errorf("load order access: %w", err)
	}
	if order == nil {
		return ErrBuyerAccessDenied
	}
	if order.CustomerID != nil {
		customerID, err := s.CurrentCustomerID(ctx)
		if err != nil {
			return err
		}
		if *order.CustomerID != customerID {
			return ErrBuyerAccessDenied
		}
		return nil
	}
	hashText, ok := order.Metadata["checkout_proof_sha256"].(string)
	if !ok || len(checkoutProof) != 43 {
		return ErrBuyerAccessDenied
	}
	expiresText, ok := order.Metadata["checkout_proof_expires_at"].(string)
	if !ok {
		return ErrBuyerAccessDenied
	}
	expiresAt, err := time.Parse(time.RFC3339, expiresText)
	if err != nil || !time.Now().Before(expiresAt) {
		return ErrBuyerAccessDenied
	}
	expectedHash, err := hex.DecodeString(hashText)
	if err != nil || len(expectedHash) != sha256.Size {
		return ErrBuyerAccessDenied
	}
	actualHash := sha256.Sum256([]byte(checkoutProof))
	if subtle.ConstantTimeCompare(expectedHash, actualHash[:]) != 1 {
		return ErrBuyerAccessDenied
	}
	return nil
}

func (s *BuyerAuthorizationService) RequireOrganizer(ctx context.Context, organizerPublicID string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	if s.organizers == nil || organizerPublicID == "" {
		return ErrBuyerAccessDenied
	}
	organizer, err := s.organizers.FindByPublicID(ctx, organizerPublicID)
	if err != nil {
		return fmt.Errorf("load organizer: %w", err)
	}
	if organizer == nil || organizer.UserID == nil || !organizer.CanCreateEvents() || (!user.IsSuperuser && *organizer.UserID != user.ID) {
		return ErrBuyerAccessDenied
	}
	return nil
}

// ApprovedOrganizerIDs resolves the caller's current profiles from PostgreSQL.
// A JWT claim never grants organizer access, and pending/rejected profiles are
// excluded even when their old token is still valid.
func (s *BuyerAuthorizationService) ApprovedOrganizerIDs(ctx context.Context) ([]string, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return nil, err
	}
	if s.organizers == nil {
		return nil, ErrBuyerAccessDenied
	}
	organizers, err := s.organizers.FindByUserID(ctx, user.ID)
	if err != nil {
		return nil, fmt.Errorf("load account organizers: %w", err)
	}
	ids := make([]string, 0, len(organizers))
	for _, organizer := range organizers {
		if organizer != nil && organizer.UserID != nil && *organizer.UserID == user.ID && organizer.CanCreateEvents() {
			ids = append(ids, organizer.PublicID)
		}
	}
	return ids, nil
}

func (s *BuyerAuthorizationService) RequireEventManager(ctx context.Context, eventPublicID string) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	if s.events == nil || s.organizers == nil || eventPublicID == "" {
		return ErrBuyerAccessDenied
	}
	event, err := s.events.GetByPublicID(ctx, eventPublicID)
	if err != nil {
		return fmt.Errorf("load event: %w", err)
	}
	if event == nil || event.OrganizerID == nil {
		return ErrBuyerAccessDenied
	}
	organizer, err := s.organizers.FindByID(ctx, *event.OrganizerID)
	if err != nil {
		return fmt.Errorf("load event organizer: %w", err)
	}
	if organizer == nil || organizer.UserID == nil || !organizer.CanCreateEvents() || (!user.IsSuperuser && *organizer.UserID != user.ID) {
		return ErrBuyerAccessDenied
	}
	return nil
}

func (s *BuyerAuthorizationService) RequirePublicEventOrManager(ctx context.Context, eventPublicID string) error {
	if s == nil || s.events == nil {
		return errors.New("event authorization unavailable")
	}
	if eventPublicID == "" {
		return ErrBuyerAccessDenied
	}
	event, err := s.events.GetByPublicID(ctx, eventPublicID)
	if errors.Is(err, repository.ErrEventNotFound) {
		return ErrBuyerAccessDenied
	}
	if err != nil {
		return fmt.Errorf("load event for authorization: %w", err)
	}
	if event == nil {
		return ErrBuyerAccessDenied
	}
	if event.Visibility == "public" && event.Status != "draft" && event.Status != "scheduled" && event.Status != "archived" {
		return nil
	}
	// Failed checks on nonpublic records must not disclose their existence.
	if s.RequireEventManager(ctx, eventPublicID) != nil && s.RequireSuperuser(ctx) != nil {
		return ErrBuyerAccessDenied
	}
	return nil
}

func (s *BuyerAuthorizationService) actor(ctx context.Context) (*entities.User, error) {
	publicID, ok := osmicontext.GetUserID(ctx)
	if !ok || s == nil || s.users == nil {
		return nil, ErrBuyerAuthenticationRequired
	}
	user, err := s.users.GetByPublicID(ctx, publicID)
	if err != nil {
		if errors.Is(err, repository.ErrUserNotFound) {
			return nil, ErrBuyerAuthenticationRequired
		}
		return nil, fmt.Errorf("load authenticated user: %w", err)
	}
	if user == nil {
		return nil, ErrBuyerAuthenticationRequired
	}
	if !user.IsActive {
		return nil, ErrBuyerAuthenticationRequired
	}
	return user, nil
}

func (s *BuyerAuthorizationService) RequireSuperuser(ctx context.Context) error {
	user, err := s.actor(ctx)
	if err != nil {
		return err
	}
	if !user.IsSuperuser {
		return ErrBuyerAccessDenied
	}
	return nil
}

func (s *BuyerAuthorizationService) RequireAuthenticated(ctx context.Context) error {
	_, err := s.actor(ctx)
	return err
}

func (s *BuyerAuthorizationService) CurrentCustomerID(ctx context.Context) (int64, error) {
	user, err := s.actor(ctx)
	if err != nil {
		return 0, err
	}
	if s.customers == nil {
		return 0, ErrBuyerAccessDenied
	}
	customer, err := s.customers.GetByUserID(ctx, user.ID)
	if err != nil {
		if errors.Is(err, repository.ErrCustomerNotFound) {
			return 0, ErrBuyerAccessDenied
		}
		return 0, fmt.Errorf("load customer profile: %w", err)
	}
	if customer == nil {
		return 0, ErrBuyerAccessDenied
	}
	if !customer.IsActive || customer.UserID == nil || *customer.UserID != user.ID {
		return 0, ErrBuyerAccessDenied
	}
	return customer.ID, nil
}

func (s *BuyerAuthorizationService) RequireTicketOwner(ctx context.Context, ticket *entities.Ticket) (int64, error) {
	customerID, err := s.CurrentCustomerID(ctx)
	if err != nil {
		return 0, err
	}
	if ticket == nil || ticket.CustomerID == nil || *ticket.CustomerID != customerID {
		return 0, ErrBuyerAccessDenied
	}
	return customerID, nil
}

func (s *BuyerAuthorizationService) RequireCustomerOwner(ctx context.Context, customer *entities.Customer) error {
	customerID, err := s.CurrentCustomerID(ctx)
	if err != nil {
		return err
	}
	if customer == nil || customer.ID != customerID {
		return ErrBuyerAccessDenied
	}
	return nil
}
