// internal/application/handlers/grpc/ticket_handler.go
package grpc

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	osmi "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	commondto "github.com/osmitickets-stack/osmi-server/internal/api/dto/common"
	ticketdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/ticket"
	"github.com/osmitickets-stack/osmi-server/internal/api/helpers"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/enums"
	"github.com/osmitickets-stack/osmi-server/internal/infrastructure/qr"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type TicketHandler struct {
	osmi.UnimplementedOsmiServiceServer
	ticketService *services.TicketService
	buyerAccess   buyerAuthorizer
}

func (h *TicketHandler) SetBuyerAuthorization(access buyerAuthorizer) { h.buyerAccess = access }

func NewTicketHandler(ticketService *services.TicketService) *TicketHandler {
	return &TicketHandler{
		ticketService: ticketService,
	}
}

// The old standalone reservation is disconnected from the order/payment
// transaction. Checkout reserves inventory through CreateOrder instead.
func (h *TicketHandler) ReserveTicket(ctx context.Context, req *osmi.ReserveTicketRequest) (*osmi.TicketResponse, error) {
	return nil, status.Error(codes.Unimplemented, "use order checkout for reservations")
}

// CheckInTicket maneja el check-in de tickets
func (h *TicketHandler) CheckInTicket(
	ctx context.Context,
	req *osmi.CheckInTicketRequest,
) (*osmi.CheckInTicketResponse, error) {
	if req == nil {
		return nil, status.Error(
			codes.InvalidArgument,
			"request is required",
		)
	}

	if strings.TrimSpace(req.Credential) == "" {
		return nil, status.Error(
			codes.InvalidArgument,
			"credential is required",
		)
	}

	if strings.TrimSpace(req.EventId) == "" {
		return nil, status.Error(
			codes.InvalidArgument,
			"event_id is required",
		)
	}

	checkinReq := &ticketdto.CheckInTicketRequest{
		Credential: req.Credential,
		EventID:    req.EventId,
		Method:     req.Method,
		Location:   req.Location,
	}

	result, err := h.ticketService.CheckInTicket(
		ctx,
		checkinReq,
	)
	if err != nil {
		switch {
		case errors.Is(
			err,
			services.ErrCheckInAuthenticationRequired,
		):
			return nil, status.Error(
				codes.Unauthenticated,
				"authentication required",
			)

		case errors.Is(
			err,
			services.ErrCheckInUserInactive,
		):
			return nil, status.Error(
				codes.Unauthenticated,
				"user is inactive",
			)

		case errors.Is(
			err,
			services.ErrCheckInPermissionDenied,
		):
			return nil, status.Error(
				codes.PermissionDenied,
				"not authorized to check in tickets for this event",
			)

		case errors.Is(
			err,
			services.ErrTicketCredentialRequired,
		):
			return nil, status.Error(
				codes.InvalidArgument,
				"credential is required",
			)

		case errors.Is(
			err,
			services.ErrTicketCredentialInvalid,
		):
			return nil, status.Error(
				codes.PermissionDenied,
				"invalid ticket credential",
			)

		case errors.Is(
			err,
			services.ErrTicketCredentialTicketNotFound,
		):
			return nil, status.Error(
				codes.NotFound,
				"ticket not found",
			)

		case errors.Is(
			err,
			services.ErrTicketCheckInEventRequired,
		):
			return nil, status.Error(
				codes.InvalidArgument,
				"event_id is required",
			)

		case errors.Is(
			err,
			services.ErrTicketCheckInEventInvalid,
		):
			return nil, status.Error(
				codes.InvalidArgument,
				"event_id is invalid",
			)

		case errors.Is(
			err,
			services.ErrTicketCheckInEventNotFound,
		):
			return nil, status.Error(
				codes.NotFound,
				"event not found",
			)

		case errors.Is(
			err,
			services.ErrTicketCheckInMethodInvalid,
		):
			return nil, status.Error(
				codes.InvalidArgument,
				"check-in method is invalid",
			)

		case errors.Is(
			err,
			services.ErrTicketCheckInLocationInvalid,
		):
			return nil, status.Error(
				codes.InvalidArgument,
				"check-in location is invalid",
			)

		default:
			return nil, status.Error(
				codes.Internal,
				"failed to check in ticket",
			)
		}
	}

	resp := &osmi.CheckInTicketResponse{
		Accepted:   result.Accepted,
		Result:     result.Result,
		TicketId:   result.TicketPublicID,
		TicketCode: result.TicketCode,
		EventId:    result.EventPublicID,
		Status:     result.Status,
	}

	if result.CheckedInAt != nil {
		resp.CheckedInAt = timestamppb.New(
			*result.CheckedInAt,
		)
	}

	return resp, nil
}

// TransferTicket maneja la transferencia de tickets
func (h *TicketHandler) TransferTicket(ctx context.Context, req *osmi.TransferTicketRequest) (*osmi.TicketResponse, error) {
	if h.buyerAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.buyerAccess.RequireAuthenticated(ctx); err != nil {
		return nil, privateAccessError(err)
	}
	if req.TicketId == "" {
		return nil, status.Error(codes.InvalidArgument, "ticket_id is required")
	}
	// 🔥 COMENTADO: validación de from_customer_id (temporalmente)
	// if req.FromCustomerId == "" {
	//     return nil, status.Error(codes.InvalidArgument, "from_customer_id is required")
	// }
	if req.ToCustomerId == "" {
		return nil, status.Error(codes.InvalidArgument, "to_customer_id is required")
	}

	current, err := h.ticketService.GetTicket(ctx, req.TicketId)
	if err != nil {
		return nil, status.Error(codes.NotFound, "record not found")
	}
	ownerID, err := h.buyerAccess.RequireTicketOwner(ctx, current)
	if err != nil {
		return nil, privateAccessError(err)
	}
	transferReq := &ticketdto.TransferTicketRequest{
		TicketID:        req.TicketId,
		FromCustomerID:  req.FromCustomerId,
		OwnerCustomerID: ownerID,
		ToCustomerID:    req.ToCustomerId,
		Token:           req.Token,
	}

	ticket, err := h.ticketService.TransferTicket(ctx, transferReq)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "ticket transfer unavailable")
	}

	return h.ticketToProto(ticket), nil
}

// UpdateTicket actualiza información de un ticket
func (h *TicketHandler) UpdateTicket(ctx context.Context, req *osmi.UpdateTicketRequest) (*osmi.TicketResponse, error) {
	if h.buyerAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.buyerAccess.RequireSuperuser(ctx); err != nil {
		return nil, adminAccessError(err)
	}
	if req.Status != nil {
		return nil, status.Error(codes.PermissionDenied, "ticket status requires a dedicated operation")
	}
	if req.TicketId == "" {
		return nil, status.Error(codes.InvalidArgument, "ticket_id is required")
	}

	updateReq := &ticketdto.UpdateTicketRequest{
		AttendeeName:  req.AttendeeName,
		AttendeeEmail: req.AttendeeEmail,
		AttendeePhone: req.AttendeePhone,
		Status:        req.Status,
	}

	ticket, err := h.ticketService.UpdateTicket(ctx, req.TicketId, updateReq)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "ticket could not be updated")
	}

	return h.ticketToProto(ticket), nil
}

// GetTicket obtiene un ticket por ID
func (h *TicketHandler) GetTicket(ctx context.Context, req *osmi.GetTicketRequest) (*osmi.TicketResponse, error) {
	if h.buyerAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.buyerAccess.RequireAuthenticated(ctx); err != nil {
		return nil, privateAccessError(err)
	}
	if req.Id == "" {
		return nil, status.Error(codes.InvalidArgument, "ticket id is required")
	}

	ticket, err := h.ticketService.GetTicket(ctx, req.Id)
	if err != nil {
		return nil, status.Error(codes.NotFound, "record not found")
	}
	_, ownerErr := h.buyerAccess.RequireTicketOwner(ctx, ticket)
	owner := ownerErr == nil && ticket.PaidHistory
	if !owner {
		if adminErr := h.buyerAccess.RequireSuperuser(ctx); adminErr != nil {
			if ownerErr == nil {
				return nil, status.Error(codes.NotFound, "record not found")
			}
			return nil, privateAccessError(ownerErr)
		}
	}

	response := h.ticketToProto(ticket)
	if !owner {
		return response, nil
	}
	response.CustomerName = ticket.HolderName
	return withPrivateTicketQR(response, ticket, true)
}

func withPrivateTicketQR(response *osmi.TicketResponse, ticket *entities.Ticket, includeCredential bool) (*osmi.TicketResponse, error) {
	if ticket.Status == "sold" && ticket.CheckedInAt == nil && !ticket.RefundHeld &&
		(ticket.OrderPaymentStatus == "paid" || ticket.OrderPaymentStatus == "partially_refunded") &&
		ticket.QRCodeData != nil && *ticket.QRCodeData != "" {
		image, err := qr.GenerateQRBase64(*ticket.QRCodeData)
		if err != nil {
			return nil, status.Error(codes.Internal, "ticket image unavailable")
		}
		if includeCredential {
			response.QrCredential = *ticket.QRCodeData
		}
		response.QrPngBase64 = image
	}
	return response, nil
}

// ListTickets lista tickets con filtros y paginación
func (h *TicketHandler) ListTickets(ctx context.Context, req *osmi.ListTicketsRequest) (*osmi.TicketListResponse, error) {
	if h.buyerAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	filter := &ticketdto.TicketFilter{
		PaidHistoryOnly: true,
		EventPublicID:   req.EventId,
		Status:          req.Status,
		DateFrom:        req.DateFrom,
		DateTo:          req.DateTo,
	}

	pagination := commondto.Pagination{
		Page:     int(req.Page),
		PageSize: int(req.PageSize),
	}
	if pagination.Page <= 0 {
		pagination.Page = 1
	}
	if pagination.PageSize <= 0 {
		pagination.PageSize = 20
	}
	if pagination.PageSize > 100 {
		pagination.PageSize = 100
	}
	if req.Status != "" && !enums.TicketStatus(req.Status).IsValid() {
		return nil, status.Error(codes.InvalidArgument, "invalid ticket status")
	}
	customerID, err := h.buyerAccess.CurrentCustomerID(ctx)
	if err != nil {
		return nil, privateAccessError(err)
	}
	filter.CustomerID = &customerID

	tickets, total, err := h.ticketService.ListTickets(ctx, filter, pagination)
	if err != nil {
		return nil, status.Error(codes.Internal, "ticket list unavailable")
	}

	pbTickets := make([]*osmi.TicketResponse, 0, len(tickets))
	for _, ticket := range tickets {
		pbTickets = append(pbTickets, h.ticketToProto(ticket))
	}

	totalPages := int32(0)
	if pagination.PageSize > 0 {
		totalPages = int32((int(total) + pagination.PageSize - 1) / pagination.PageSize)
	}

	return &osmi.TicketListResponse{
		Tickets:    pbTickets,
		TotalCount: int32(total),
		Page:       int32(pagination.Page),
		PageSize:   int32(pagination.PageSize),
		TotalPages: totalPages,
	}, nil
}

// GetTicketStats obtiene estadísticas de tickets para un evento
func (h *TicketHandler) GetTicketStats(ctx context.Context, req *osmi.GetTicketStatsRequest) (*osmi.TicketStatsResponse, error) {
	if h.buyerAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.buyerAccess.RequireSuperuser(ctx); err != nil {
		return nil, adminAccessError(err)
	}
	if req.EventId == "" {
		return nil, status.Error(codes.InvalidArgument, "event_id is required")
	}

	stats, err := h.ticketService.GetTicketStats(ctx, req.EventId)
	if err != nil {
		return nil, status.Error(codes.NotFound, "record not found")
	}

	return &osmi.TicketStatsResponse{
		TotalTickets:     stats.TotalTickets,
		AvailableTickets: stats.AvailableTickets,
		SoldTickets:      stats.SoldTickets,
		ReservedTickets:  stats.ReservedTickets,
		CheckedInTickets: stats.CheckedInTickets,
		CancelledTickets: stats.CancelledTickets,
		RefundedTickets:  stats.RefundedTickets,
		TotalRevenue:     stats.TotalRevenue,
		AvgTicketPrice:   stats.AvgTicketPrice,
		CheckInRate:      stats.CheckInRate,
	}, nil
}

// The legacy path is intentionally unavailable; /v1/tickets scopes by actor.
func (h *TicketHandler) GetUserTickets(ctx context.Context, _ *osmi.GetUserTicketsRequest) (*osmi.TicketListResponse, error) {
	if h.buyerAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.buyerAccess.RequireAuthenticated(ctx); err != nil {
		return nil, privateAccessError(err)
	}
	return nil, status.Error(codes.Unimplemented, "use the authenticated ticket list")
}

// The legacy customer-ID path is intentionally unavailable.
func (h *TicketHandler) GetCustomerTickets(ctx context.Context, _ *osmi.GetCustomerTicketsRequest) (*osmi.TicketListResponse, error) {
	if h.buyerAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.buyerAccess.RequireAuthenticated(ctx); err != nil {
		return nil, privateAccessError(err)
	}
	return nil, status.Error(codes.Unimplemented, "use the authenticated ticket list")
}

// ticketToProto convierte una entidad Ticket a protobuf TicketResponse
func (h *TicketHandler) ticketToProto(ticket *entities.Ticket) *osmi.TicketResponse {
	if ticket == nil {
		return nil
	}

	return &osmi.TicketResponse{
		TicketId:  ticket.PublicID,
		Status:    ticket.Status,
		Code:      ticket.Code,
		QrCodeUrl: "",
		EventName: ticket.EventName,
		EventDate: func() string {
			if ticket.EventStartsAt != nil {
				return ticket.EventStartsAt.Format(time.RFC3339Nano)
			}
			return ""
		}(),
		Location:       ticket.Location,
		Price:          ticket.FinalPrice,
		CategoryName:   ticket.CategoryName,
		SeatNumber:     "",
		CustomerName:   "",
		CustomerEmail:  "",
		UserName:       "",
		CreatedAt:      timestamppb.New(ticket.CreatedAt),
		UsedAt:         helpers.SafeTimePtr(ticket.CheckedInAt),
		TicketTypeName: ticket.TicketTypeName,
		EventTimezone:  ticket.EventTimezone,
		AccessOnHold:   ticket.RefundHeld,
		Currency:       ticket.Currency,
	}
}

// safeStringID convierte un *int64 a string
func safeStringID(id *int64) string {
	if id == nil {
		return ""
	}
	return strconv.FormatInt(*id, 10)
}

// ExpireReservations libera reservas expiradas
func (h *TicketHandler) ExpireReservations(ctx context.Context, req *osmi.Empty) (*osmi.ExpireReservationsResponse, error) {
	if h.buyerAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.buyerAccess.RequireSuperuser(ctx); err != nil {
		return nil, adminAccessError(err)
	}
	count, err := h.ticketService.ReleaseExpiredReservations(ctx)
	if err != nil {
		return nil, status.Error(codes.Internal, "reservation expiry unavailable")
	}

	return &osmi.ExpireReservationsResponse{
		ExpiredCount: int32(count),
	}, nil
}

func (h *TicketHandler) ValidateTicketCredential(
	ctx context.Context,
	req *osmi.ValidateTicketCredentialRequest,
) (*osmi.ValidateTicketCredentialResponse, error) {
	if strings.TrimSpace(req.GetCredential()) == "" {
		return nil, status.Error(
			codes.InvalidArgument,
			"credential is required",
		)
	}

	result, err := h.ticketService.VerifyTicketCredential(
		ctx,
		req.GetCredential(),
		req.GetEventId(),
	)
	if err != nil {
		switch {
		case errors.Is(err, services.ErrCheckInAuthenticationRequired), errors.Is(err, services.ErrCheckInUserInactive):
			return nil, status.Error(codes.Unauthenticated, "authentication required")
		case errors.Is(err, services.ErrCheckInPermissionDenied):
			return nil, status.Error(codes.PermissionDenied, "not authorized to validate tickets for this event")
		case errors.Is(err, services.ErrTicketCheckInEventRequired), errors.Is(err, services.ErrTicketCheckInEventInvalid):
			return nil, status.Error(codes.InvalidArgument, "invalid event ID")
		case errors.Is(err, services.ErrTicketCheckInEventNotFound):
			return nil, status.Error(codes.NotFound, "event not found")
		case errors.Is(err, services.ErrTicketCheckInWrongEvent):
			return nil, status.Error(codes.PermissionDenied, "ticket does not belong to this event")
		case errors.Is(
			err,
			services.ErrTicketCredentialRequired,
		):
			return nil, status.Error(
				codes.InvalidArgument,
				"credential is required",
			)

		case errors.Is(
			err,
			services.ErrTicketCredentialInvalid,
		):
			return nil, status.Error(
				codes.PermissionDenied,
				"invalid ticket credential",
			)

		case errors.Is(
			err,
			services.ErrTicketCredentialTicketNotFound,
		):
			return nil, status.Error(
				codes.NotFound,
				"ticket not found",
			)

		default:
			return nil, status.Error(
				codes.Internal,
				"failed to validate ticket credential",
			)
		}
	}

	resp := &osmi.ValidateTicketCredentialResponse{
		Authentic:    result.Authentic,
		CanCheckIn:   result.CanCheckIn,
		Result:       result.Result,
		TicketId:     result.TicketPublicID,
		TicketCode:   result.TicketCode,
		EventId:      result.EventID,
		TicketTypeId: result.TicketTypeID,
		Status:       result.Status,
	}

	if result.CheckedInAt != nil {
		resp.CheckedInAt = timestamppb.New(
			*result.CheckedInAt,
		)
	}

	if result.LastValidatedAt != nil {
		resp.LastValidatedAt = timestamppb.New(
			*result.LastValidatedAt,
		)
	}

	return resp, nil
}
