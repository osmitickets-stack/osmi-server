// internal/application/handlers/grpc/handler.go
package grpc

import (
	"context"
	"log"

	osmi "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Handler unificado que implementa la interfaz completa de OsmiServiceServer
type Handler struct {
	osmi.UnimplementedOsmiServiceServer
	organizerService  *services.OrganizerService
	organizerAccess   *services.BuyerAuthorizationService
	customerHandler   *CustomerHandler
	ticketHandler     *TicketHandler
	userHandler       *UserHandler
	eventHandler      *EventHandler
	categoryHandler   *CategoryHandler
	ticketTypeHandler *TicketTypeHandler
	orderHandler      *OrderHandler
	paymentHandler    *PaymentHandler
	webhookHandler    *WebhookHandler
	refundHandler     *TicketRefundHandler
	guestRecovery     *services.GuestPurchaseRecovery
	buyerSupport      *services.BuyerSupport
}

// Refund endpoints remain unavailable until explicitly wired by the server.
func (h *Handler) SetTicketRefundHandler(refund *TicketRefundHandler) { h.refundHandler = refund }

func (h *Handler) ListMyOrganizers(ctx context.Context, req *osmi.Empty) (*osmi.MyOrganizerListResponse, error) {
	return h.eventHandler.ListMyOrganizers(ctx, req)
}

func NewHandler(
	customerHandler *CustomerHandler,
	ticketHandler *TicketHandler,
	userHandler *UserHandler,
	eventHandler *EventHandler,
	categoryHandler *CategoryHandler,
	ticketTypeHandler *TicketTypeHandler,
	orderHandler *OrderHandler,
	paymentHandler *PaymentHandler,
	webhookHandler *WebhookHandler,
) *Handler {
	return &Handler{
		customerHandler:   customerHandler,
		ticketHandler:     ticketHandler,
		userHandler:       userHandler,
		eventHandler:      eventHandler,
		categoryHandler:   categoryHandler,
		ticketTypeHandler: ticketTypeHandler,
		orderHandler:      orderHandler,
		paymentHandler:    paymentHandler,
		webhookHandler:    webhookHandler,
	}
}

// ============ TICKET TYPES ============
func (h *Handler) CreateTicketType(ctx context.Context, req *osmi.CreateTicketTypeRequest) (*osmi.TicketTypeResponse, error) {
	return h.ticketTypeHandler.CreateTicketType(ctx, req)
}

func (h *Handler) GetTicketType(ctx context.Context, req *osmi.GetTicketTypeRequest) (*osmi.TicketTypeResponse, error) {
	return h.ticketTypeHandler.GetTicketType(ctx, req)
}

func (h *Handler) ListTicketTypes(ctx context.Context, req *osmi.ListTicketTypesRequest) (*osmi.TicketTypeListResponse, error) {
	return h.ticketTypeHandler.ListTicketTypes(ctx, req)
}

func (h *Handler) UpdateTicketType(ctx context.Context, req *osmi.UpdateTicketTypeRequest) (*osmi.TicketTypeResponse, error) {
	return h.ticketTypeHandler.UpdateTicketType(ctx, req)
}

func (h *Handler) DeleteTicketType(ctx context.Context, req *osmi.DeleteTicketTypeRequest) (*osmi.Empty, error) {
	return h.ticketTypeHandler.DeleteTicketType(ctx, req)
}

// ============ CATEGORIES ============
func (h *Handler) CreateCategory(ctx context.Context, req *osmi.CreateCategoryRequest) (*osmi.CategoryResponse, error) {
	return h.categoryHandler.CreateCategory(ctx, req)
}

func (h *Handler) GetEventCategories(ctx context.Context, req *osmi.GetEventCategoriesRequest) (*osmi.CategoryListResponse, error) {
	return h.categoryHandler.GetEventCategories(ctx, req)
}

// ============ CUSTOMERS ============
func (h *Handler) CreateCustomer(ctx context.Context, req *osmi.CreateCustomerRequest) (*osmi.CustomerResponse, error) {
	return h.customerHandler.CreateCustomer(ctx, req)
}

func (h *Handler) GetCustomer(ctx context.Context, req *osmi.GetCustomerRequest) (*osmi.CustomerResponse, error) {
	return h.customerHandler.GetCustomer(ctx, req)
}

func (h *Handler) UpdateCustomer(ctx context.Context, req *osmi.UpdateCustomerRequest) (*osmi.CustomerResponse, error) {
	return h.customerHandler.UpdateCustomer(ctx, req)
}

func (h *Handler) ListCustomers(ctx context.Context, req *osmi.ListCustomersRequest) (*osmi.CustomerListResponse, error) {
	return h.customerHandler.ListCustomers(ctx, req)
}

func (h *Handler) GetCustomerStats(ctx context.Context, req *osmi.Empty) (*osmi.CustomerStatsResponse, error) {
	return h.customerHandler.GetCustomerStats(ctx, req)
}

func (h *Handler) GetCustomerTickets(ctx context.Context, req *osmi.GetCustomerTicketsRequest) (*osmi.TicketListResponse, error) {
	return h.ticketHandler.GetCustomerTickets(ctx, req)
}

// ============ TICKETS ============
func (h *Handler) ReserveTicket(ctx context.Context, req *osmi.ReserveTicketRequest) (*osmi.TicketResponse, error) {
	return h.ticketHandler.ReserveTicket(ctx, req)
}

func (h *Handler) CheckInTicket(
	ctx context.Context,
	req *osmi.CheckInTicketRequest,
) (*osmi.CheckInTicketResponse, error) {
	return h.ticketHandler.CheckInTicket(ctx, req)
}

func (h *Handler) TransferTicket(ctx context.Context, req *osmi.TransferTicketRequest) (*osmi.TicketResponse, error) {
	return h.ticketHandler.TransferTicket(ctx, req)
}

func (h *Handler) ListTickets(ctx context.Context, req *osmi.ListTicketsRequest) (*osmi.TicketListResponse, error) {
	return h.ticketHandler.ListTickets(ctx, req)
}

func (h *Handler) GetUserTickets(ctx context.Context, req *osmi.GetUserTicketsRequest) (*osmi.TicketListResponse, error) {
	return h.ticketHandler.GetUserTickets(ctx, req)
}

func (h *Handler) UpdateTicketStatus(ctx context.Context, req *osmi.UpdateTicketStatusRequest) (*osmi.TicketResponse, error) {
	return h.ticketHandler.UpdateTicketStatus(ctx, req)
}

func (h *Handler) UpdateTicket(ctx context.Context, req *osmi.UpdateTicketRequest) (*osmi.TicketResponse, error) {
	return h.ticketHandler.UpdateTicket(ctx, req)
}

func (h *Handler) GetTicketDetails(ctx context.Context, req *osmi.GetTicketRequest) (*osmi.TicketResponse, error) {
	return h.ticketHandler.GetTicket(ctx, req)
}

func (h *Handler) GetTicketStats(ctx context.Context, req *osmi.GetTicketStatsRequest) (*osmi.TicketStatsResponse, error) {
	return h.ticketHandler.GetTicketStats(ctx, req)
}

func (h *Handler) ValidateTicketCredential(
	ctx context.Context,
	req *osmi.ValidateTicketCredentialRequest,
) (*osmi.ValidateTicketCredentialResponse, error) {
	return h.ticketHandler.ValidateTicketCredential(
		ctx,
		req,
	)
}

// ============ USERS ============
func (h *Handler) CreateUser(ctx context.Context, req *osmi.CreateUserRequest) (*osmi.UserResponse, error) {
	return h.userHandler.CreateUser(ctx, req)
}

func (h *Handler) ConfirmCustomerRegistration(ctx context.Context, req *osmi.ConfirmCustomerRegistrationRequest) (*osmi.UserResponse, error) {
	return h.userHandler.ConfirmCustomerRegistration(ctx, req)
}

func (h *Handler) GetUser(ctx context.Context, req *osmi.GetUserRequest) (*osmi.UserResponse, error) {
	return h.userHandler.GetUser(ctx, req)
}

func (h *Handler) UpdateUser(ctx context.Context, req *osmi.UpdateUserRequest) (*osmi.UserResponse, error) {
	return h.userHandler.UpdateUser(ctx, req)
}

func (h *Handler) DeleteUser(ctx context.Context, req *osmi.DeleteUserRequest) (*osmi.Empty, error) {
	return h.userHandler.DeleteUser(ctx, req)
}

func (h *Handler) Login(ctx context.Context, req *osmi.LoginRequest) (*osmi.LoginResponse, error) {
	return h.userHandler.Login(ctx, req)
}

func (h *Handler) Logout(ctx context.Context, req *osmi.LogoutRequest) (*osmi.Empty, error) {
	return h.userHandler.Logout(ctx, req)
}

func (h *Handler) RefreshToken(ctx context.Context, req *osmi.RefreshTokenRequest) (*osmi.RefreshTokenResponse, error) {
	return h.userHandler.RefreshToken(ctx, req)
}

func (h *Handler) ListUsers(ctx context.Context, req *osmi.ListUsersRequest) (*osmi.UserListResponse, error) {
	return h.userHandler.ListUsers(ctx, req)
}

// ============ EVENTS ============
func (h *Handler) CreateEvent(ctx context.Context, req *osmi.CreateEventRequest) (*osmi.EventResponse, error) {
	log.Println("✅ Handler.CreateEvent llamado")
	return h.eventHandler.CreateEvent(ctx, req)
}

func (h *Handler) GetEvent(ctx context.Context, req *osmi.GetEventRequest) (*osmi.EventResponse, error) {
	return h.eventHandler.GetEvent(ctx, req)
}

func (h *Handler) ListEvents(ctx context.Context, req *osmi.ListEventsRequest) (*osmi.EventListResponse, error) {
	return h.eventHandler.ListEvents(ctx, req)
}

func (h *Handler) UpdateEvent(ctx context.Context, req *osmi.UpdateEventRequest) (*osmi.EventResponse, error) {
	return h.eventHandler.UpdateEvent(ctx, req)
}

// ============ HEALTH ============
func (h *Handler) HealthCheck(ctx context.Context, req *osmi.Empty) (*osmi.HealthResponse, error) {
	log.Println("✅ HealthCheck llamado")
	return &osmi.HealthResponse{
		Status:    "healthy",
		Service:   "osmi-server",
		Version:   "1.0.0",
		Timestamp: timestamppb.Now(),
	}, nil
}

// ============ ORDERS ============
func (h *Handler) CreateOrder(ctx context.Context, req *osmi.CreateOrderRequest) (*osmi.OrderResponse, error) {
	return h.orderHandler.CreateOrder(ctx, req)
}

func (h *Handler) CheckCheckoutAttemptRelease(ctx context.Context, req *osmi.CheckCheckoutAttemptReleaseRequest) (*osmi.CheckCheckoutAttemptReleaseResponse, error) {
	return h.orderHandler.CheckCheckoutAttemptRelease(ctx, req)
}

// ============ PAYMENTS ============
func (h *Handler) CreatePayment(ctx context.Context, req *osmi.CreatePaymentRequest) (*osmi.PaymentProcessingResponse, error) {
	return h.paymentHandler.CreatePayment(ctx, req)
}

// CreatePaymentIntent crea un PaymentIntent de Stripe
func (h *Handler) CreatePaymentIntent(ctx context.Context, req *osmi.CreatePaymentIntentRequest) (*osmi.PaymentIntentResponse, error) {
	return h.paymentHandler.CreatePaymentIntent(ctx, req)
}

func (h *Handler) GetOrderConfirmation(
	ctx context.Context,
	req *osmi.GetOrderConfirmationRequest,
) (*osmi.OrderConfirmationResponse, error) {
	return h.paymentHandler.GetOrderConfirmation(ctx, req)
}

func (h *Handler) HandleWebhook(ctx context.Context, req *osmi.WebhookRequest) (*osmi.Empty, error) {
	return h.webhookHandler.HandleWebhook(ctx, req)
}
