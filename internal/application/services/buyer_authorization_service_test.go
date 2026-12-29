package services

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	osmicontext "github.com/osmitickets-stack/osmi-server/internal/context"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

type accessUsers struct {
	repository.UserRepository
	users map[string]*entities.User
}

func (r accessUsers) GetByPublicID(_ context.Context, id string) (*entities.User, error) {
	if user := r.users[id]; user != nil {
		return user, nil
	}
	return nil, repository.ErrUserNotFound
}

type accessCustomers struct {
	repository.CustomerRepository
	customers map[int64]*entities.Customer
}

type accessOrganizers struct {
	repository.OrganizerRepository
	organizer *entities.Organizer
}

func (r accessOrganizers) FindByPublicID(_ context.Context, id string) (*entities.Organizer, error) {
	if r.organizer != nil && r.organizer.PublicID == id {
		return r.organizer, nil
	}
	return nil, errors.New("organizer not found")
}
func (r accessOrganizers) FindByID(_ context.Context, id int64) (*entities.Organizer, error) {
	if r.organizer != nil && r.organizer.ID == id {
		return r.organizer, nil
	}
	return nil, errors.New("organizer not found")
}
func (r accessOrganizers) FindByUserID(_ context.Context, userID int64) ([]*entities.Organizer, error) {
	if r.organizer != nil && r.organizer.UserID != nil && *r.organizer.UserID == userID {
		return []*entities.Organizer{r.organizer}, nil
	}
	return nil, nil
}

func TestApprovedOrganizerIDsUsesCurrentApprovalAndAccountState(t *testing.T) {
	ownerID := int64(61)
	user := &entities.User{ID: ownerID, IsActive: true}
	organizer := &entities.Organizer{
		PublicID: "approved-organizer", UserID: &ownerID, IsActive: true,
		IsVerifiedField: true, VerificationStatus: "verified", ApprovalStatus: "approved",
	}
	access := NewBuyerAuthorizationService(accessUsers{users: map[string]*entities.User{"owner": user}}, nil)
	access.SetEventManagementRepos(nil, accessOrganizers{organizer: organizer})
	ctx := osmicontext.WithUserID(context.Background(), "owner")
	if ids, err := access.ApprovedOrganizerIDs(ctx); err != nil || len(ids) != 1 || ids[0] != organizer.PublicID {
		t.Fatalf("approved organizer missing: ids=%v err=%v", ids, err)
	}
	for _, approval := range []string{"pending", "rejected"} {
		organizer.ApprovalStatus = approval
		if ids, err := access.ApprovedOrganizerIDs(ctx); err != nil || len(ids) != 0 {
			t.Fatalf("%s organizer retained access: ids=%v err=%v", approval, ids, err)
		}
	}
	organizer.ApprovalStatus = "approved"
	user.IsActive = false
	if ids, err := access.ApprovedOrganizerIDs(ctx); !errors.Is(err, ErrBuyerAuthenticationRequired) || ids != nil {
		t.Fatalf("inactive account retained access: ids=%v err=%v", ids, err)
	}
}

type accessEvents struct {
	repository.EventRepository
	event *entities.Event
}

type accessOrders struct {
	repository.OrderRepository
	orders map[string]*entities.Order
}

func (r accessOrders) FindByPublicID(_ context.Context, id string) (*entities.Order, error) {
	if order := r.orders[id]; order != nil {
		return order, nil
	}
	return nil, errors.New("order not found")
}

func TestRegisteredOrderRequiresLinkedBuyerAndGuestCheckoutStaysPublic(t *testing.T) {
	userA, userB, customerA := int64(1), int64(2), int64(101)
	proof := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	hash := sha256.Sum256([]byte(proof))
	metadata := map[string]interface{}{
		"checkout_proof_sha256":     hex.EncodeToString(hash[:]),
		"checkout_proof_expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}
	access := NewBuyerAuthorizationService(accessUsers{users: map[string]*entities.User{
		"a": {ID: userA, IsActive: true}, "b": {ID: userB, IsActive: true},
	}}, accessCustomers{customers: map[int64]*entities.Customer{
		userA: {ID: customerA, UserID: &userA, IsActive: true},
		userB: {ID: 202, UserID: &userB, IsActive: true},
	}})
	access.SetOrderRepo(accessOrders{orders: map[string]*entities.Order{
		"registered": {CustomerID: &customerA, Metadata: metadata},
		"historical": {CustomerID: &customerA},
		"guest":      {Metadata: metadata},
	}})
	if err := access.RequireOrderAccess(context.Background(), "registered", proof); !errors.Is(err, ErrBuyerAuthenticationRequired) {
		t.Fatalf("anonymous registered order: %v", err)
	}
	if err := access.RequireOrderAccess(osmicontext.WithUserID(context.Background(), "b"), "registered", proof); !errors.Is(err, ErrBuyerAccessDenied) {
		t.Fatalf("foreign buyer order: %v", err)
	}
	if err := access.RequireOrderAccess(osmicontext.WithUserID(context.Background(), "a"), "registered", proof); err != nil {
		t.Fatalf("owner denied: %v", err)
	}
	if err := access.RequireOrderAccess(osmicontext.WithUserID(context.Background(), "a"), "historical", ""); err != nil {
		t.Fatalf("historical linked order owner denied: %v", err)
	}
	if err := access.RequireOrderAccess(osmicontext.WithUserID(context.Background(), "b"), "historical", ""); !errors.Is(err, ErrBuyerAccessDenied) {
		t.Fatalf("foreign buyer accessed historical linked order: %v", err)
	}
	if err := access.RequireOrderAccess(context.Background(), "guest", proof); err != nil {
		t.Fatalf("guest checkout blocked: %v", err)
	}
	if err := access.RequireOrderAccess(context.Background(), "guest", ""); !errors.Is(err, ErrBuyerAccessDenied) {
		t.Fatalf("order ID alone granted guest access: %v", err)
	}
	if err := access.RequireOrderAccess(context.Background(), "guest", proof[:42]+"x"); !errors.Is(err, ErrBuyerAccessDenied) {
		t.Fatalf("wrong proof granted guest access: %v", err)
	}
	metadata["checkout_proof_expires_at"] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if err := access.RequireOrderAccess(context.Background(), "guest", proof); !errors.Is(err, ErrBuyerAccessDenied) {
		t.Fatalf("expired proof granted guest access: %v", err)
	}
	if err := access.RequireOrderAccess(osmicontext.WithUserID(context.Background(), "a"), "registered", ""); err != nil {
		t.Fatalf("expired checkout proof blocked linked account owner: %v", err)
	}
}

func (r accessEvents) GetByPublicID(_ context.Context, id string) (*entities.Event, error) {
	if r.event != nil && r.event.PublicID == id {
		return r.event, nil
	}
	return nil, errors.New("event not found")
}

func TestEventManagementRequiresApprovedOwnerOrSuperuser(t *testing.T) {
	organizerUser := int64(11)
	organizerID := int64(20)
	access := NewBuyerAuthorizationService(accessUsers{users: map[string]*entities.User{
		"buyer": {ID: 10, IsActive: true},
		"owner": {ID: organizerUser, IsActive: true},
		"admin": {ID: 99, IsActive: true, IsSuperuser: true},
	}}, nil)
	organizer := &entities.Organizer{ID: organizerID, PublicID: "org", UserID: &organizerUser, IsActive: true, ApprovalStatus: "approved", IsVerifiedField: true, VerificationStatus: "verified"}
	event := &entities.Event{PublicID: "event", OrganizerID: &organizerID, Status: "published", Visibility: "public"}
	access.SetEventManagementRepos(accessEvents{event: event}, accessOrganizers{organizer: organizer})
	if err := access.RequirePublicEventOrManager(context.Background(), "event"); err != nil {
		t.Fatalf("public event hidden: %v", err)
	}
	event.Status = "draft"
	if err := access.RequirePublicEventOrManager(context.Background(), "event"); err == nil {
		t.Fatal("draft event exposed anonymously")
	}
	event.Status = "published"
	event.Visibility = "private"
	if err := access.RequirePublicEventOrManager(context.Background(), "event"); err == nil {
		t.Fatal("private event exposed anonymously")
	}
	for _, tc := range []struct {
		actor   string
		allowed bool
	}{
		{"buyer", false}, {"owner", true}, {"admin", true},
	} {
		ctx := osmicontext.WithUserID(context.Background(), tc.actor)
		if err := access.RequireOrganizer(ctx, "org"); (err == nil) != tc.allowed {
			t.Errorf("organizer actor=%s err=%v", tc.actor, err)
		}
		if err := access.RequireEventManager(ctx, "event"); (err == nil) != tc.allowed {
			t.Errorf("event actor=%s err=%v", tc.actor, err)
		}
	}
	for _, approval := range []string{"pending", "rejected"} {
		organizer.ApprovalStatus = approval
		if err := access.RequireOrganizer(osmicontext.WithUserID(context.Background(), "owner"), "org"); !errors.Is(err, ErrBuyerAccessDenied) {
			t.Fatalf("%s organizer created event: %v", approval, err)
		}
		if err := access.RequireEventManager(osmicontext.WithUserID(context.Background(), "owner"), "event"); !errors.Is(err, ErrBuyerAccessDenied) {
			t.Fatalf("%s organizer managed event: %v", approval, err)
		}
	}
	organizer.ApprovalStatus = "approved"
	organizer.VerificationStatus = "pending"
	if err := access.RequireEventManager(osmicontext.WithUserID(context.Background(), "owner"), "event"); !errors.Is(err, ErrBuyerAccessDenied) {
		t.Fatalf("unverified organizer managed event: %v", err)
	}
}

func (r accessCustomers) GetByUserID(_ context.Context, id int64) (*entities.Customer, error) {
	if customer := r.customers[id]; customer != nil {
		return customer, nil
	}
	return nil, repository.ErrCustomerNotFound
}

func TestBuyerAuthorizationUsesCurrentIdentityAndLinkedProfile(t *testing.T) {
	aID, bID := int64(11), int64(22)
	access := NewBuyerAuthorizationService(
		accessUsers{users: map[string]*entities.User{
			"a":        {ID: aID, PublicID: "a", Email: "same@example.test", IsActive: true},
			"b":        {ID: bID, PublicID: "b", Email: "same@example.test", IsActive: true},
			"staff":    {ID: 33, PublicID: "staff", IsStaff: true, IsActive: true},
			"admin":    {ID: 44, PublicID: "admin", IsSuperuser: true, IsActive: true},
			"inactive": {ID: 55, PublicID: "inactive", IsActive: false},
		}},
		accessCustomers{customers: map[int64]*entities.Customer{
			aID: {ID: 101, UserID: &aID, Email: "same@example.test", IsActive: true},
			bID: {ID: 202, UserID: &bID, Email: "same@example.test", IsActive: true},
		}},
	)
	ctxA := osmicontext.WithUserID(context.Background(), "a")
	ctxB := osmicontext.WithUserID(context.Background(), "b")
	owner := int64(101)
	ticket := &entities.Ticket{CustomerID: &owner}
	if got, err := access.RequireTicketOwner(ctxA, ticket); err != nil || got != owner {
		t.Fatalf("owner rejected: customer=%d error=%v", got, err)
	}
	if _, err := access.RequireTicketOwner(ctxB, ticket); !errors.Is(err, ErrBuyerAccessDenied) {
		t.Fatalf("same email granted another buyer's ticket: %v", err)
	}
	guest := &entities.Customer{ID: 303, Email: "same@example.test", IsActive: true}
	if err := access.RequireCustomerOwner(ctxA, guest); !errors.Is(err, ErrBuyerAccessDenied) {
		t.Fatalf("email claimed guest history: %v", err)
	}
	if _, err := access.RequireTicketOwner(context.Background(), ticket); !errors.Is(err, ErrBuyerAuthenticationRequired) {
		t.Fatalf("anonymous actor accepted: %v", err)
	}
	if err := access.RequireSuperuser(osmicontext.WithUserID(context.Background(), "staff")); !errors.Is(err, ErrBuyerAccessDenied) {
		t.Fatalf("staff escalated to admin: %v", err)
	}
	if err := access.RequireSuperuser(osmicontext.WithUserID(context.Background(), "admin")); err != nil {
		t.Fatalf("superuser rejected: %v", err)
	}
	if err := access.RequireAuthenticated(osmicontext.WithUserID(context.Background(), "inactive")); !errors.Is(err, ErrBuyerAuthenticationRequired) {
		t.Fatalf("inactive user accepted: %v", err)
	}
}
