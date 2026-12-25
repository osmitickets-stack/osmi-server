// internal/application/services/ticket_service.go
package services

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	commondto "github.com/osmitickets-stack/osmi-server/internal/api/dto/common"
	ticketdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/ticket"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/enums"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"github.com/osmitickets-stack/osmi-server/internal/shared/security"
)

var (
	ErrCustomerProfileNotFound = errors.New("customer profile not found")
	ErrCheckInPrincipalInvalid = errors.New(
		"check-in authorization returned invalid principal",
	)

	ErrTicketCredentialRequired = errors.New(
		"ticket credential is required",
	)

	ErrTicketCredentialInvalid = errors.New(
		"ticket credential is invalid",
	)

	ErrTicketCredentialTicketNotFound = errors.New(
		"ticket referenced by credential was not found",
	)

	ErrTicketCheckInEventRequired = errors.New(
		"event_id is required",
	)

	ErrTicketCheckInWrongEvent = errors.New(
		"ticket does not belong to this event",
	)

	ErrTicketAlreadyCheckedIn = errors.New(
		"ticket already checked in",
	)

	ErrTicketCheckInTooEarly = errors.New(
		"check-in not available yet",
	)

	ErrTicketCheckInClosed = errors.New(
		"check-in period has ended",
	)

	ErrTicketCheckInEventInvalid = errors.New(
		"event_id is invalid",
	)

	ErrTicketCheckInEventNotFound = errors.New(
		"check-in event was not found",
	)

	ErrTicketCheckInMethodInvalid = errors.New(
		"check-in method is invalid",
	)

	ErrTicketCheckInLocationInvalid = errors.New(
		"check-in location is invalid",
	)
)

type TicketService struct {
	ticketRepo           repository.TicketRepository
	ticketTypeRepo       repository.TicketTypeRepository
	eventRepo            repository.EventRepository
	customerRepo         repository.CustomerRepository
	orderRepo            repository.OrderRepository
	ticketCredential     *security.TicketCredentialService
	checkInAuthorization CheckInAuthorizer
	buyerSupportScanner  bool
}

func NewTicketService(
	ticketRepo repository.TicketRepository,
	ticketTypeRepo repository.TicketTypeRepository,
	eventRepo repository.EventRepository,
	customerRepo repository.CustomerRepository,
	orderRepo repository.OrderRepository,
	ticketCredential *security.TicketCredentialService,
) *TicketService {
	return &TicketService{
		ticketRepo:       ticketRepo,
		ticketTypeRepo:   ticketTypeRepo,
		eventRepo:        eventRepo,
		customerRepo:     customerRepo,
		orderRepo:        orderRepo,
		ticketCredential: ticketCredential,
	}
}

func (s *TicketService) SetCheckInAuthorization(
	authorization CheckInAuthorizer,
) {
	s.checkInAuthorization = authorization
}

// ReserveTicket reserva un ticket con bloqueo FOR UPDATE
func (s *TicketService) ReserveTicket(ctx context.Context, req *ticketdto.ReserveTicketRequest) (*entities.Ticket, error) {
	if req.TicketID == "" {
		return nil, errors.New("ticket_type_id is required")
	}

	quantity := 1

	// Iniciar transacción
	tx, err := s.ticketRepo.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to start transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	ticketType, err := s.ticketTypeRepo.FindByPublicID(ctx, req.TicketID)
	if err != nil {
		return nil, fmt.Errorf("ticket type not found: %w", err)
	}

	// 🔥 USAR BLOQUEO FOR UPDATE
	err = s.ticketTypeRepo.ReserveTicketWithLock(ctx, tx, ticketType.ID, quantity)
	if err != nil {
		return nil, err
	}

	event, err := s.eventRepo.GetByID(ctx, ticketType.EventID)
	if err != nil {
		return nil, fmt.Errorf("event not found: %w", err)
	}

	if !event.AllowReservations {
		return nil, errors.New("event does not allow reservations")
	}

	if s.ticketCredential == nil {
		return nil, errors.New(
			"ticket credential service is not configured",
		)
	}

	now := time.Now()
	reservationExpiresAt := now.Add(15 * time.Minute)

	ticketPublicID := uuid.New().String()

	qrCredential, err := s.ticketCredential.Sign(
		ticketPublicID,
	)
	if err != nil {
		return nil, fmt.Errorf(
			"failed to generate ticket credential: %w",
			err,
		)
	}

	ticket := &entities.Ticket{
		PublicID:             ticketPublicID,
		TicketTypeID:         ticketType.ID,
		EventID:              event.ID,
		CustomerID:           nil,
		Code:                 s.generateTicketCode(event.ID, ticketType.ID, 0),
		SecretHash:           uuid.New().String(),
		QRCodeData:           &qrCredential,
		Status:               string(enums.TicketStatusReserved),
		FinalPrice:           ticketType.GetFinalPrice(),
		Currency:             ticketType.Currency,
		TaxAmount:            ticketType.BasePrice * ticketType.TaxRate,
		ReservedAt:           &now,
		ReservationExpiresAt: &reservationExpiresAt,
		CreatedAt:            now,
		UpdatedAt:            now,
	}

	if err := ticket.Validate(); err != nil {
		return nil, fmt.Errorf("invalid ticket: %w", err)
	}

	err = s.ticketRepo.CreateTx(ctx, tx, ticket)
	if err != nil {
		return nil, fmt.Errorf("failed to create reservation: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return ticket, nil
}

// CheckInTicket consume una credencial firmada de ticket de forma atómica.
func (s *TicketService) CheckInTicket(
	ctx context.Context,
	req *ticketdto.CheckInTicketRequest,
) (*ticketdto.TicketCheckInResponse, error) {
	if req == nil {
		return nil, ErrTicketCredentialRequired
	}

	credential := strings.TrimSpace(req.Credential)
	if credential == "" {
		return nil, ErrTicketCredentialRequired
	}

	eventPublicID := strings.TrimSpace(req.EventID)
	if eventPublicID == "" {
		return nil, ErrTicketCheckInEventRequired
	}

	eventUUID, err := uuid.Parse(eventPublicID)
	if err != nil || eventUUID.String() != eventPublicID {
		return nil, ErrTicketCheckInEventInvalid
	}

	if s.checkInAuthorization == nil {
		return nil, errors.New(
			"check-in authorization service is not configured",
		)
	}

	// Autorizar al actor ANTES de inspeccionar la credencial.
	//
	// Esto evita que un usuario autenticado pero no autorizado pueda
	// utilizar el endpoint como oráculo para descubrir si un QR es válido.
	principal, err := s.checkInAuthorization.Authorize(
		ctx,
		eventPublicID,
	)
	if err != nil {
		return nil, err
	}

	if principal == nil ||
		principal.UserID <= 0 ||
		strings.TrimSpace(principal.UserPublicID) == "" ||
		strings.TrimSpace(principal.AccessRole) == "" {
		return nil, ErrCheckInPrincipalInvalid
	}

	if s.ticketCredential == nil {
		return nil, errors.New(
			"ticket credential service is not configured",
		)
	}

	// Verificar la firma DESPUÉS de autorizar al actor y ANTES de tocar la base de datos.
	// El cliente no puede elegir qué ticket consumir:
	// el UUID proviene exclusivamente de la credencial firmada.
	ticketPublicID, support, err := s.verifyScannerCredential(credential)
	if err != nil {
		return nil, fmt.Errorf(
			"%w: %v",
			ErrTicketCredentialInvalid,
			err,
		)
	}

	// Resolver UUID público del evento a su ID interno.
	event, err := s.eventRepo.GetByPublicID(ctx, eventPublicID)
	if err != nil {
		return nil, fmt.Errorf(
			"failed to load check-in event: %w",
			err,
		)
	}
	if event == nil {
		return nil, ErrTicketCheckInEventNotFound
	}

	method := strings.TrimSpace(req.Method)
	if method == "" {
		method = "qr_code"
	}
	if len(method) > 50 {
		return nil, ErrTicketCheckInMethodInvalid
	}

	location := strings.TrimSpace(req.Location)
	if len(location) > 100 {
		return nil, ErrTicketCheckInLocationInvalid
	}

	tx, err := s.ticketRepo.BeginTx(ctx)
	if err != nil {
		return nil, fmt.Errorf(
			"failed to start check-in transaction: %w",
			err,
		)
	}
	defer tx.Rollback(ctx)

	// Éste es el punto crítico de concurrencia.
	//
	// El primer scanner bloquea la fila. Un segundo scanner del
	// mismo ticket tendrá que esperar hasta que esta transacción
	// termine y después observará el nuevo estado checked_in.
	var ticket *entities.Ticket
	if support {
		ticket, err = s.lockBuyerSupportTicket(ctx, tx, ticketPublicID)
	} else {
		ticket, err = s.ticketRepo.GetByPublicIDForUpdate(ctx, tx, ticketPublicID)
	}
	if err != nil {
		if errors.Is(err, ErrTicketCredentialInvalid) {
			return nil, err
		}
		if errors.Is(err, repository.ErrTicketNotFound) {
			return nil, ErrTicketCredentialTicketNotFound
		}

		return nil, fmt.Errorf(
			"failed to lock ticket for check-in: %w",
			err,
		)
	}

	if ticket == nil {
		return nil, ErrTicketCredentialTicketNotFound
	}

	if !support && !matchesTicketCredential(ticket, ticketPublicID, credential) {
		return nil, ErrTicketCredentialInvalid
	}

	result := &ticketdto.TicketCheckInResponse{
		Accepted:       false,
		Result:         "NOT_ELIGIBLE",
		TicketPublicID: ticket.PublicID,
		TicketCode:     ticket.Code,
		EventPublicID:  event.PublicID,
		Status:         ticket.Status,
		CheckedInAt:    ticket.CheckedInAt,
	}

	// Un QR válido de otro evento jamás puede consumirse
	// usando el contexto del evento equivocado.
	if ticket.EventID != event.ID {
		result.Result = "WRONG_EVENT"
		return result, nil
	}
	held, err := s.ticketRepo.IsRefundHeld(ctx, ticket.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect refund processing hold: %w", err)
	}
	if held {
		result.Result = "REFUND_PROCESSING"
		return result, nil
	}

	// Defensa ante datos inconsistentes además del status.
	if ticket.Status == string(enums.TicketStatusCheckedIn) ||
		ticket.CheckedInAt != nil {
		result.Result = "ALREADY_CHECKED_IN"
		return result, nil
	}

	switch ticket.Status {
	case string(enums.TicketStatusReserved):
		result.Result = "NOT_PAID"
		return result, nil

	case string(enums.TicketStatusRefunded):
		result.Result = "REFUNDED"
		return result, nil

	case string(enums.TicketStatusCancelled):
		result.Result = "CANCELLED"
		return result, nil

	case string(enums.TicketStatusSold):
		// Continúa al check-in.

	default:
		result.Result = "NOT_ELIGIBLE"
		return result, nil
	}

	now := time.Now()

	if now.Before(event.StartsAt.Add(-1 * time.Hour)) {
		result.Result = "TOO_EARLY"
		return result, nil
	}

	if now.After(event.EndsAt.Add(2 * time.Hour)) {
		result.Result = "CHECKIN_CLOSED"
		return result, nil
	}

	// El actor autorizado queda registrado en tickets.checked_in_by.
	checkedBy := principal.UserID

	err = s.ticketRepo.CheckInTx(
		ctx,
		tx,
		ticket.ID,
		now,
		method,
		location,
		&checkedBy,
	)
	if err != nil {
		return nil, fmt.Errorf(
			"failed to persist atomic ticket check-in: %w",
			err,
		)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf(
			"failed to commit ticket check-in: %w",
			err,
		)
	}

	result.Accepted = true
	result.Result = "CHECKED_IN"
	result.Status = string(enums.TicketStatusCheckedIn)
	result.CheckedInAt = &now

	return result, nil
}

// TransferTicket transfiere un ticket
func (s *TicketService) TransferTicket(ctx context.Context, req *ticketdto.TransferTicketRequest) (*entities.Ticket, error) {
	if req.TicketID == "" {
		return nil, errors.New("ticket_id is required")
	}
	if req.ToCustomerID == "" {
		return nil, errors.New("to_customer_id is required")
	}
	if req.OwnerCustomerID <= 0 {
		return nil, ErrBuyerAccessDenied
	}

	ticket, err := s.ticketRepo.GetByPublicID(ctx, req.TicketID)
	if err != nil {
		return nil, fmt.Errorf("ticket not found: %w", err)
	}

	if ticket.CustomerID == nil || *ticket.CustomerID != req.OwnerCustomerID {
		return nil, ErrBuyerAccessDenied
	}

	if !ticket.CanBeTransferred() {
		return nil, errors.New("ticket cannot be transferred")
	}

	toCustomer, err := s.customerRepo.GetByPublicID(ctx, req.ToCustomerID)
	if err != nil {
		return nil, fmt.Errorf("recipient customer not found: %w", err)
	}
	if toCustomer == nil || !toCustomer.IsActive || toCustomer.UserID == nil || toCustomer.ID == req.OwnerCustomerID {
		return nil, errors.New("recipient must have a distinct active account")
	}

	transferToken := uuid.New().String()
	if s.ticketCredential == nil {
		return nil, errors.New("ticket credential service is not configured")
	}
	newCredential, err := s.ticketCredential.SignFresh(ticket.PublicID)
	if err != nil {
		return nil, fmt.Errorf("rotate transferred ticket credential: %w", err)
	}

	err = s.ticketRepo.Transfer(ctx, ticket.ID, req.OwnerCustomerID, toCustomer.ID, transferToken, newCredential)
	if err != nil {
		return nil, fmt.Errorf("transfer failed: %w", err)
	}

	updatedTicket, err := s.ticketRepo.GetByID(ctx, ticket.ID)
	if err != nil {
		return nil, fmt.Errorf("ticket transferred but retrieval failed: %w", err)
	}

	return updatedTicket, nil
}

// GetTicketStats obtiene estadísticas de tickets para un evento
func (s *TicketService) GetTicketStats(ctx context.Context, eventID string) (*ticketdto.TicketStatsResponse, error) {
	event, err := s.eventRepo.GetByPublicID(ctx, eventID)
	if err != nil {
		return nil, fmt.Errorf("event not found: %w", err)
	}

	stats, err := s.ticketRepo.GetEventStats(ctx, event.PublicID)
	if err != nil {
		return nil, fmt.Errorf("failed to get ticket stats: %w", err)
	}

	checkInRate := 0.0
	if stats.SoldTickets > 0 {
		checkInRate = float64(stats.CheckedInTickets) / float64(stats.SoldTickets)
	}

	return &ticketdto.TicketStatsResponse{
		TotalTickets:     stats.TotalTickets,
		AvailableTickets: stats.AvailableTickets,
		SoldTickets:      stats.SoldTickets,
		ReservedTickets:  stats.ReservedTickets,
		CheckedInTickets: stats.CheckedInTickets,
		CancelledTickets: stats.CancelledTickets,
		RefundedTickets:  stats.RefundedTickets,
		TotalRevenue:     stats.TotalRevenue,
		AvgTicketPrice:   stats.AvgTicketPrice,
		CheckInRate:      checkInRate,
	}, nil
}

// GetTicket obtiene un ticket por su ID público
func (s *TicketService) GetTicket(ctx context.Context, ticketID string) (*entities.Ticket, error) {
	ticket, err := s.ticketRepo.GetByPublicID(ctx, ticketID)
	if err != nil {
		return nil, fmt.Errorf("ticket not found: %w", err)
	}
	return ticket, nil
}

// GetTicketByCode obtiene un ticket por su código
func (s *TicketService) GetTicketByCode(ctx context.Context, code string) (*entities.Ticket, error) {
	ticket, err := s.ticketRepo.GetByCode(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("ticket not found with code %s: %w", code, err)
	}
	return ticket, nil
}

// ListTickets lista tickets con filtros y paginación
func (s *TicketService) ListTickets(ctx context.Context, filter *ticketdto.TicketFilter, pagination commondto.Pagination) ([]*entities.Ticket, int64, error) {
	repoFilter := &repository.TicketFilter{
		Limit:  pagination.PageSize,
		Offset: (pagination.Page - 1) * pagination.PageSize,
	}

	if filter != nil {
		repoFilter.PaidHistoryOnly = filter.PaidHistoryOnly
		if filter.EventPublicID != "" {
			event, err := s.eventRepo.GetByPublicID(ctx, filter.EventPublicID)
			if errors.Is(err, repository.ErrEventNotFound) {
				return []*entities.Ticket{}, 0, nil
			}
			if err != nil {
				return nil, 0, fmt.Errorf("resolve ticket event filter: %w", err)
			}
			repoFilter.EventID = &event.ID
		}
		if filter.EventID != nil {
			repoFilter.EventID = filter.EventID
		}
		if filter.CustomerID != nil {
			repoFilter.CustomerID = filter.CustomerID
		}
		if filter.OrderID != nil {
			repoFilter.OrderID = filter.OrderID
		}
		if filter.Status != "" {
			status := enums.TicketStatus(filter.Status)
			if status.IsValid() {
				repoFilter.Status = []enums.TicketStatus{status}
			}
		}
		if filter.TicketTypeID != nil {
			repoFilter.TicketTypeID = filter.TicketTypeID
		}
		if filter.DateFrom != "" {
			if t, err := time.Parse(time.RFC3339, filter.DateFrom); err == nil {
				repoFilter.CreatedFrom = &t
			}
		}
		if filter.DateTo != "" {
			if t, err := time.Parse(time.RFC3339, filter.DateTo); err == nil {
				repoFilter.CreatedTo = &t
			}
		}
		if filter.Code != "" {
			repoFilter.Code = &filter.Code
		}
	}

	return s.ticketRepo.Find(ctx, repoFilter)
}

// GetTicketsByEvent obtiene todos los tickets de un evento
func (s *TicketService) GetTicketsByEvent(ctx context.Context, eventID string) ([]*entities.Ticket, error) {
	event, err := s.eventRepo.GetByPublicID(ctx, eventID)
	if err != nil {
		return nil, fmt.Errorf("event not found: %w", err)
	}

	filter := &repository.TicketFilter{
		EventID: &event.ID,
	}
	tickets, _, err := s.ticketRepo.Find(ctx, filter)
	return tickets, err
}

// GetTicketsByCustomer obtiene tickets de un cliente
func (s *TicketService) GetTicketsByCustomer(ctx context.Context, customerID string, filter *ticketdto.TicketFilter, pagination commondto.Pagination) ([]*entities.Ticket, int64, error) {
	customer, err := s.customerRepo.GetByPublicID(ctx, customerID)
	if err != nil {
		return nil, 0, fmt.Errorf("customer not found: %w", err)
	}

	repoFilter := &repository.TicketFilter{
		CustomerID: &customer.ID,
		Limit:      pagination.PageSize,
		Offset:     (pagination.Page - 1) * pagination.PageSize,
	}

	if filter != nil {
		if filter.Status != "" {
			status := enums.TicketStatus(filter.Status)
			if status.IsValid() {
				repoFilter.Status = []enums.TicketStatus{status}
			}
		}
		if filter.DateFrom != "" {
			if t, err := time.Parse(time.RFC3339, filter.DateFrom); err == nil {
				repoFilter.CreatedFrom = &t
			}
		}
		if filter.DateTo != "" {
			if t, err := time.Parse(time.RFC3339, filter.DateTo); err == nil {
				repoFilter.CreatedTo = &t
			}
		}
	}

	return s.ticketRepo.Find(ctx, repoFilter)
}

// UpdateTicket actualiza información de un ticket (incluyendo status)
func (s *TicketService) UpdateTicket(ctx context.Context, ticketID string, req *ticketdto.UpdateTicketRequest) (*entities.Ticket, error) {
	ticket, err := s.ticketRepo.GetByPublicID(ctx, ticketID)
	if err != nil {
		return nil, fmt.Errorf("ticket not found: %w", err)
	}

	if req.AttendeeName != nil {
		ticket.AttendeeName = req.AttendeeName
	}
	if req.AttendeeEmail != nil {
		ticket.AttendeeEmail = req.AttendeeEmail
	}
	if req.AttendeePhone != nil {
		ticket.AttendeePhone = req.AttendeePhone
	}

	// RESERVED → SOLD es una transición financiera.
	// Solo PaymentService.ProcessPaidOrder puede realizarla después
	// de que Stripe haya confirmado el pago.
	if req.Status != nil && *req.Status != ticket.Status {
		newStatus := enums.TicketStatus(*req.Status)

		if newStatus == enums.TicketStatusSold {
			return nil, fmt.Errorf(
				"ticket cannot be marked as sold through UpdateTicket",
			)
		}

		if !enums.CanTransitionTicket(
			enums.TicketStatus(ticket.Status),
			newStatus,
		) {
			return nil, fmt.Errorf(
				"invalid status transition from %s to %s",
				ticket.Status,
				*req.Status,
			)
		}

		now := time.Now()

		switch newStatus {
		case enums.TicketStatusCancelled:
			ticket.CancelledAt = &now
		case enums.TicketStatusRefunded:
			ticket.RefundedAt = &now
		}

		ticket.Status = *req.Status
	}

	ticket.UpdatedAt = time.Now()

	err = s.ticketRepo.Update(ctx, ticket)
	if err != nil {
		return nil, fmt.Errorf("failed to update ticket: %w", err)
	}

	return ticket, nil
}

// CancelTicket cancela un ticket
func (s *TicketService) CancelTicket(ctx context.Context, ticketID string) (*entities.Ticket, error) {
	ticket, err := s.ticketRepo.GetByPublicID(ctx, ticketID)
	if err != nil {
		return nil, fmt.Errorf("ticket not found: %w", err)
	}

	if !ticket.CanBeCancelled() {
		return nil, errors.New("ticket cannot be cancelled")
	}

	err = s.ticketRepo.Cancel(ctx, ticket.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to cancel ticket: %w", err)
	}

	updatedTicket, err := s.ticketRepo.GetByID(ctx, ticket.ID)
	if err != nil {
		return nil, fmt.Errorf("ticket cancelled but retrieval failed: %w", err)
	}

	return updatedTicket, nil
}

// RefundTicket reembolsa un ticket
func (s *TicketService) RefundTicket(ctx context.Context, ticketID string) (*entities.Ticket, error) {
	ticket, err := s.ticketRepo.GetByPublicID(ctx, ticketID)
	if err != nil {
		return nil, fmt.Errorf("ticket not found: %w", err)
	}

	if !ticket.CanBeRefunded() {
		return nil, errors.New("ticket cannot be refunded")
	}

	err = s.ticketRepo.Refund(ctx, ticket.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to refund ticket: %w", err)
	}

	updatedTicket, err := s.ticketRepo.GetByID(ctx, ticket.ID)
	if err != nil {
		return nil, fmt.Errorf("ticket refunded but retrieval failed: %w", err)
	}

	return updatedTicket, nil
}

// ValidateTicketCredential autentica una credencial QR emitida por OSMI.
//
// IMPORTANTE:
// Esta operación NO consume el ticket.
// No modifica status, checked_in_at ni ningún otro estado.
// Solamente:
//  1. autoriza al usuario para el evento;
//  2. verifica firma y pertenencia al evento;
//  3. carga el ticket sin modificarlo.
func (s *TicketService) ValidateTicketCredential(
	ctx context.Context,
	credential string,
	eventPublicID string,
) (*entities.Ticket, error) {
	credential = strings.TrimSpace(credential)

	if credential == "" {
		return nil, ErrTicketCredentialRequired
	}

	eventPublicID = strings.TrimSpace(eventPublicID)
	if eventPublicID == "" {
		return nil, ErrTicketCheckInEventRequired
	}

	eventUUID, err := uuid.Parse(eventPublicID)
	if err != nil || eventUUID.String() != eventPublicID {
		return nil, ErrTicketCheckInEventInvalid
	}

	if s.checkInAuthorization == nil {
		return nil, errors.New(
			"check-in authorization service is not configured",
		)
	}

	// Autorizar al actor ANTES de inspeccionar la credencial.
	//
	// Esto evita que un usuario autenticado pero no autorizado pueda
	// utilizar el endpoint como oráculo para descubrir si un QR es válido.
	principal, err := s.checkInAuthorization.Authorize(
		ctx,
		eventPublicID,
	)
	if err != nil {
		return nil, err
	}

	if principal == nil ||
		principal.UserID <= 0 ||
		strings.TrimSpace(principal.UserPublicID) == "" ||
		strings.TrimSpace(principal.AccessRole) == "" {
		return nil, ErrCheckInPrincipalInvalid
	}

	if s.ticketCredential == nil {
		return nil, errors.New(
			"ticket credential service is not configured",
		)
	}

	ticketPublicID, support, err := s.verifyScannerCredential(credential)
	if err != nil {
		return nil, fmt.Errorf(
			"%w: %v",
			ErrTicketCredentialInvalid,
			err,
		)
	}

	event, err := s.eventRepo.GetByPublicID(ctx, eventPublicID)
	if err != nil {
		return nil, fmt.Errorf("failed to load validation event: %w", err)
	}
	if event == nil {
		return nil, ErrTicketCheckInEventNotFound
	}

	var ticket *entities.Ticket
	if support {
		tx, txErr := s.ticketRepo.BeginTx(ctx)
		if txErr != nil {
			return nil, txErr
		}
		defer tx.Rollback(ctx)
		ticket, err = s.lockBuyerSupportTicket(ctx, tx, ticketPublicID)
	} else {
		ticket, err = s.ticketRepo.GetByPublicID(ctx, ticketPublicID)
	}
	if err != nil {
		if errors.Is(err, ErrTicketCredentialInvalid) {
			return nil, err
		}
		if errors.Is(err, repository.ErrTicketNotFound) {
			return nil, ErrTicketCredentialTicketNotFound
		}

		return nil, fmt.Errorf(
			"failed to load ticket from credential: %w",
			err,
		)
	}

	if ticket == nil {
		return nil, ErrTicketCredentialTicketNotFound
	}

	// Defensa de consistencia.
	//
	// El UUID obtenido de la firma debe coincidir exactamente
	// con el ticket recuperado de PostgreSQL.
	if !support && !matchesTicketCredential(ticket, ticketPublicID, credential) {
		return nil, ErrTicketCredentialInvalid
	}

	if ticket.EventID != event.ID {
		return nil, ErrTicketCheckInWrongEvent
	}

	return ticket, nil
}

func matchesTicketCredential(ticket *entities.Ticket, id, credential string) bool {
	return ticket.PublicID == id && ticket.QRCodeData != nil &&
		subtle.ConstantTimeCompare([]byte(*ticket.QRCodeData), []byte(credential)) == 1
}

// ValidateTicket valida un ticket por código y hash
func (s *TicketService) ValidateTicket(ctx context.Context, code, secretHash string) (*entities.Ticket, error) {
	ticket, err := s.ticketRepo.ValidateTicket(ctx, code, secretHash)
	if err != nil {
		return nil, fmt.Errorf("invalid ticket: %w", err)
	}
	return ticket, nil
}

// generateTicketCode genera un código único para el ticket usando UUID
func (s *TicketService) generateTicketCode(eventID, ticketTypeID int64, attempt int) string {
	return fmt.Sprintf("TKT-%d-%d-%s", eventID, ticketTypeID, uuid.New().String()[:8])
}

// ReleaseExpiredReservations libera todas las reservas expiradas
func (s *TicketService) ReleaseExpiredReservations(ctx context.Context) (int64, error) {
	// 🔥 Iniciar transacción
	tx, err := s.ticketRepo.BeginTx(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to start transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	// Liberar reservas expiradas
	count, err := s.ticketTypeRepo.ReleaseExpiredReservationsTx(ctx, tx)
	if err != nil {
		return 0, fmt.Errorf("failed to release expired reservations: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("failed to commit transaction: %w", err)
	}

	log.Printf("✅ Liberadas %d reservas expiradas", count)
	return count, nil
}

func (s *TicketService) GetCustomerIDByUserID(ctx context.Context, userID string) (int64, error) {
	publicID, err := uuid.Parse(userID)
	if err != nil || publicID == uuid.Nil {
		return 0, errors.New("authenticated user ID is invalid")
	}
	tx, err := s.ticketRepo.BeginTx(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin customer lookup: %w", err)
	}
	defer tx.Rollback(ctx)
	var customerID int64
	err = tx.QueryRow(ctx, `
		SELECT c.id
		FROM crm.customers c
		JOIN auth.users u ON u.id=c.user_id
		WHERE u.public_uuid=$1 AND u.is_active AND c.is_active
	`, publicID).Scan(&customerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrCustomerProfileNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("read customer profile: %w", err)
	}
	return customerID, nil
}

func (s *TicketService) VerifyTicketCredential(
	ctx context.Context,
	credential string,
	eventPublicID string,
) (*ticketdto.TicketCredentialValidationResponse, error) {
	ticket, err := s.ValidateTicketCredential(
		ctx,
		credential,
		eventPublicID,
	)
	if err != nil {
		return nil, err
	}
	held, err := s.ticketRepo.IsRefundHeld(ctx, ticket.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect refund processing hold: %w", err)
	}

	result := &ticketdto.TicketCredentialValidationResponse{
		Authentic:       true,
		CanCheckIn:      false,
		Result:          "VALID_CREDENTIAL",
		TicketPublicID:  ticket.PublicID,
		TicketCode:      ticket.Code,
		EventID:         ticket.EventID,
		TicketTypeID:    ticket.TicketTypeID,
		Status:          ticket.Status,
		CheckedInAt:     ticket.CheckedInAt,
		LastValidatedAt: ticket.LastValidatedAt,
	}

	switch ticket.Status {
	case string(enums.TicketStatusSold):
		if held {
			result.Result = "REFUND_PROCESSING"
		} else {
			result.CanCheckIn = true
			result.Result = "VALID"
		}

	case string(enums.TicketStatusCheckedIn):
		result.Result = "ALREADY_CHECKED_IN"

	case string(enums.TicketStatusReserved):
		result.Result = "NOT_PAID"

	case string(enums.TicketStatusRefunded):
		result.Result = "REFUNDED"

	case string(enums.TicketStatusCancelled):
		result.Result = "CANCELLED"

	default:
		result.Result = "NOT_ELIGIBLE"
	}

	return result, nil
}
