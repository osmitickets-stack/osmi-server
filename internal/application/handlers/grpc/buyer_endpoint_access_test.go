package grpc

import (
	"context"
	"testing"

	osmi "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	osmicontext "github.com/osmitickets-stack/osmi-server/internal/context"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type accessTicketRepo struct {
	repository.TicketRepository
	ticket *entities.Ticket
}

func (r accessTicketRepo) GetByPublicID(_ context.Context, id string) (*entities.Ticket, error) {
	if r.ticket != nil && r.ticket.PublicID == id {
		return r.ticket, nil
	}
	return nil, repository.ErrTicketNotFound
}

type endpointBuyerAccess struct{ ownerID int64 }

type deniedEventAccess struct{}

func (deniedEventAccess) ApprovedOrganizerIDs(context.Context) ([]string, error) {
	return nil, services.ErrBuyerAccessDenied
}

func (deniedEventAccess) RequireSuperuser(context.Context) error {
	return services.ErrBuyerAccessDenied
}

func (deniedEventAccess) RequireOrganizer(context.Context, string) error {
	return services.ErrBuyerAccessDenied
}
func (deniedEventAccess) RequireEventManager(context.Context, string) error {
	return services.ErrBuyerAccessDenied
}
func (deniedEventAccess) RequirePublicEventOrManager(context.Context, string) error {
	return services.ErrBuyerAccessDenied
}

func TestBuyerCannotManageOrganizerResources(t *testing.T) {
	ctx := osmicontext.WithUserID(context.Background(), "buyer")
	event := NewEventHandler(nil)
	event.SetEventAuthorization(deniedEventAccess{})
	if _, err := event.CreateEvent(ctx, &osmi.CreateEventRequest{OrganizerId: "foreign"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("create event: %v", err)
	}
	if _, err := event.UpdateEvent(ctx, &osmi.UpdateEventRequest{PublicId: "foreign"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("update event: %v", err)
	}
	category := NewCategoryHandler(nil)
	category.SetEventAuthorization(deniedEventAccess{})
	if _, err := category.CreateCategory(ctx, &osmi.CreateCategoryRequest{EventId: "foreign"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("category: %v", err)
	}
	ticketType := NewTicketTypeHandler(nil)
	ticketType.SetEventAuthorization(deniedEventAccess{})
	if _, err := ticketType.CreateTicketType(ctx, &osmi.CreateTicketTypeRequest{EventId: "foreign"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ticket type: %v", err)
	}
}

func TestBuyerCannotInvokeLegacyPaymentCreation(t *testing.T) {
	handler := NewPaymentHandler(nil)
	handler.SetBuyerAuthorization(endpointBuyerAccess{ownerID: 101})
	_, err := handler.CreatePayment(osmicontext.WithUserID(context.Background(), "a"), &osmi.CreatePaymentRequest{OrderId: "another-order"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("buyer reached direct payment creation: %v", err)
	}
}

func TestBuyerCannotTriggerReservationExpiry(t *testing.T) {
	handler := NewTicketHandler(services.NewTicketService(nil, nil, nil, nil, nil, nil))
	handler.SetBuyerAuthorization(endpointBuyerAccess{ownerID: 101})
	_, err := handler.ExpireReservations(osmicontext.WithUserID(context.Background(), "a"), &osmi.Empty{})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("buyer reached reservation expiry: %v", err)
	}
}

func (a endpointBuyerAccess) RequireAuthenticated(ctx context.Context) error {
	if _, ok := osmicontext.GetUserID(ctx); !ok {
		return services.ErrBuyerAuthenticationRequired
	}
	return nil
}
func (a endpointBuyerAccess) RequireSuperuser(ctx context.Context) error {
	if err := a.RequireAuthenticated(ctx); err != nil {
		return err
	}
	if id, _ := osmicontext.GetUserID(ctx); id == "admin" {
		return nil
	}
	return services.ErrBuyerAccessDenied
}
func (a endpointBuyerAccess) CurrentCustomerID(ctx context.Context) (int64, error) {
	if err := a.RequireAuthenticated(ctx); err != nil {
		return 0, err
	}
	return a.ownerID, nil
}
func (a endpointBuyerAccess) RequireTicketOwner(ctx context.Context, ticket *entities.Ticket) (int64, error) {
	if err := a.RequireAuthenticated(ctx); err != nil {
		return 0, err
	}
	id, _ := osmicontext.GetUserID(ctx)
	if id == "a" && ticket != nil && ticket.CustomerID != nil && *ticket.CustomerID == a.ownerID {
		return a.ownerID, nil
	}
	return 0, services.ErrBuyerAccessDenied
}
func (a endpointBuyerAccess) RequireCustomerOwner(ctx context.Context, customer *entities.Customer) error {
	if err := a.RequireAuthenticated(ctx); err != nil {
		return err
	}
	id, _ := osmicontext.GetUserID(ctx)
	if id == "a" && customer != nil && customer.ID == a.ownerID {
		return nil
	}
	return services.ErrBuyerAccessDenied
}

func (a endpointBuyerAccess) RequireOrderAccess(ctx context.Context, _, _ string) error {
	return a.RequireAuthenticated(ctx)
}

func TestPrivateTicketEndpointsEnforceOwnership(t *testing.T) {
	owner := int64(101)
	credential := "isolated-current-credential"
	ticket := &entities.Ticket{PublicID: "ticket-a", CustomerID: &owner, Status: "sold", QRCodeData: &credential, PaidHistory: true, OrderPaymentStatus: "paid"}
	handler := NewTicketHandler(services.NewTicketService(accessTicketRepo{ticket: ticket}, nil, nil, nil, nil, nil))
	handler.SetBuyerAuthorization(endpointBuyerAccess{ownerID: owner})
	if summary := handler.ticketToProto(ticket); summary.GetQrCredential() != "" || summary.GetQrPngBase64() != "" {
		t.Fatal("list or transfer response exposed the QR credential")
	}
	for _, tc := range []struct {
		name, actor string
		want        codes.Code
		wantQR      bool
	}{
		{"anonymous", "", codes.Unauthenticated, false},
		{"another buyer", "b", codes.NotFound, false},
		{"owner", "a", codes.OK, true},
		{"administrator cannot extract buyer QR", "admin", codes.OK, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.actor != "" {
				ctx = osmicontext.WithUserID(ctx, tc.actor)
			}
			result, err := handler.GetTicket(ctx, &osmi.GetTicketRequest{Id: "ticket-a"})
			if status.Code(err) != tc.want {
				t.Fatalf("code=%v want=%v", status.Code(err), tc.want)
			}
			if tc.wantQR && (result.GetQrCredential() != credential || result.GetQrPngBase64() == "") {
				t.Fatal("owner could not retrieve the current QR")
			}
			if !tc.wantQR && (result.GetQrCredential() != "" || result.GetQrPngBase64() != "") {
				t.Fatal("non-owner received the QR credential")
			}
			if tc.want != codes.OK {
				_, err = handler.TransferTicket(ctx, &osmi.TransferTicketRequest{TicketId: "ticket-a", ToCustomerId: "recipient"})
				if status.Code(err) != tc.want {
					t.Fatalf("transfer code=%v want=%v", status.Code(err), tc.want)
				}
			}
		})
	}
	state := "refunded"
	_, err := handler.UpdateTicket(osmicontext.WithUserID(context.Background(), "admin"), &osmi.UpdateTicketRequest{TicketId: "ticket-a", Status: &state})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("financial status update code=%v", status.Code(err))
	}
}

func TestCustomerManagementRequiresAdministrator(t *testing.T) {
	handler := NewCustomerHandler(nil)
	handler.SetBuyerAuthorization(endpointBuyerAccess{ownerID: 101})
	ctx := osmicontext.WithUserID(context.Background(), "a")
	if _, err := handler.ListCustomers(ctx, &osmi.ListCustomersRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("buyer listed customers: %v", err)
	}
	if _, err := handler.CreateCustomer(ctx, &osmi.CreateCustomerRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("buyer created customer: %v", err)
	}
	if _, err := handler.UpdateCustomer(ctx, &osmi.UpdateCustomerRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("buyer updated customer: %v", err)
	}
}

func TestUserProfileRoutesRejectAnotherBuyer(t *testing.T) {
	handler := NewUserHandler(nil, "unused-test-secret")
	handler.SetBuyerAuthorization(endpointBuyerAccess{ownerID: 101})
	ctx := osmicontext.WithUserID(context.Background(), "a")
	if _, err := handler.GetUser(ctx, &osmi.GetUserRequest{UserId: "b"}); status.Code(err) != codes.NotFound {
		t.Fatalf("buyer read another user: %v", err)
	}
	if _, err := handler.UpdateUser(ctx, &osmi.UpdateUserRequest{UserId: "b"}); status.Code(err) != codes.NotFound {
		t.Fatalf("buyer changed another user: %v", err)
	}
	if _, err := handler.ListUsers(ctx, &osmi.ListUsersRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("buyer listed users: %v", err)
	}
}
