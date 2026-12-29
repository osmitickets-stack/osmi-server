// internal/application/handlers/grpc/event_handler.go
package grpc

import (
	"context"
	"strings"
	"time"

	osmi "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	commondto "github.com/osmitickets-stack/osmi-server/internal/api/dto/common"
	eventdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/event"
	"github.com/osmitickets-stack/osmi-server/internal/api/helpers"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type EventHandler struct {
	osmi.UnimplementedOsmiServiceServer
	eventService *services.EventService
	eventAccess  eventAuthorizer
}

func (h *EventHandler) SetEventAuthorization(access eventAuthorizer) { h.eventAccess = access }

func NewEventHandler(eventService *services.EventService) *EventHandler {
	return &EventHandler{
		eventService: eventService,
	}
}

func (h *EventHandler) ListMyOrganizers(ctx context.Context, _ *osmi.Empty) (*osmi.MyOrganizerListResponse, error) {
	if h.eventAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	ids, err := h.eventAccess.ApprovedOrganizerIDs(ctx)
	if err != nil {
		return nil, eventAccessError(err)
	}
	response := &osmi.MyOrganizerListResponse{Organizers: make([]*osmi.MyOrganizerResponse, 0, len(ids))}
	for _, id := range ids {
		response.Organizers = append(response.Organizers, &osmi.MyOrganizerResponse{PublicUuid: id})
	}
	return response, nil
}

// ============================================================================
// MÉTODOS PRINCIPALES
//============================================================================

// CreateEvent maneja la creación de un nuevo evento
func (h *EventHandler) CreateEvent(ctx context.Context, req *osmi.CreateEventRequest) (*osmi.EventResponse, error) {
	if h.eventAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.eventAccess.RequireOrganizer(ctx, req.GetOrganizerId()); err != nil {
		return nil, eventAccessError(err)
	}
	if req.Name == "" {
		return nil, status.Error(codes.InvalidArgument, "name is required")
	}

	if req.OrganizerId == "" {
		return nil, status.Error(codes.InvalidArgument, "organizer_id is required")
	}

	if req.StartDate == "" {
		return nil, status.Error(codes.InvalidArgument, "start_date is required")
	}

	if req.EndDate == "" {
		return nil, status.Error(codes.InvalidArgument, "end_date is required")
	}

	startsAt, err := time.Parse(time.RFC3339, req.StartDate)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid start_date format (use RFC3339)")
	}

	endsAt, err := time.Parse(time.RFC3339, req.EndDate)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid end_date format (use RFC3339)")
	}

	// Procesar Tags (de string a []string)
	var tags []string
	if req.Tags != "" {
		tags = strings.Split(req.Tags, ",")
		for i, tag := range tags {
			tags[i] = strings.TrimSpace(tag)
		}
	}

	createReq := &eventdto.CreateEventRequest{
		Name:                req.Name,
		Slug:                req.Name,
		Description:         req.Description,
		ShortDescription:    req.ShortDescription,
		OrganizerID:         req.OrganizerId,
		VenueID:             req.VenueId,
		PrimaryCategoryID:   req.PrimaryCategoryId,
		CategoryIDs:         req.CategoryIds,
		StartsAt:            startsAt.Format(time.RFC3339),
		EndsAt:              endsAt.Format(time.RFC3339),
		DoorsOpenAt:         "",
		DoorsCloseAt:        "",
		Timezone:            req.Timezone,
		EventType:           req.EventType,
		CoverImageURL:       req.CoverImageUrl,
		BannerImageURL:      req.BannerImageUrl,
		VenueName:           req.VenueName,
		AddressFull:         req.AddressFull,
		City:                req.City,
		State:               req.State,
		Country:             req.Country,
		Visibility:          req.Visibility,
		IsFeatured:          req.IsFeatured,
		IsFree:              req.IsFree,
		MaxAttendees:        int(req.MaxAttendees),
		MinAttendees:        int(req.MinAttendees),
		Tags:                tags,
		AgeRestriction:      int(req.AgeRestriction),
		RequiresApproval:    req.RequiresApproval,
		AllowReservations:   req.AllowReservations,
		ReservationDuration: int(req.ReservationDuration),
	}
	event, err := h.eventService.CreateEvent(ctx, createReq)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "event could not be created")
	}
	return h.eventWithTicketCount(ctx, event)
}

// GetEvent obtiene un evento por su ID público
func (h *EventHandler) GetEvent(ctx context.Context, req *osmi.GetEventRequest) (*osmi.EventResponse, error) {
	if req.PublicId == "" {
		return nil, status.Error(codes.InvalidArgument, "event public_id is required")
	}
	if h.eventAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.eventAccess.RequirePublicEventOrManager(ctx, req.PublicId); err != nil {
		return nil, publicEventReadError(err)
	}

	event, err := h.eventService.GetEvent(ctx, req.PublicId)
	if err != nil {
		return nil, publicEventReadError(err)
	}

	return h.eventWithTicketCount(ctx, event)
}

// ListEvents lista eventos con filtros y paginación
func (h *EventHandler) ListEvents(ctx context.Context, req *osmi.ListEventsRequest) (*osmi.EventListResponse, error) {
	if h.eventAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	publicOnly := req.OrganizerId == ""
	if !publicOnly {
		if err := h.eventAccess.RequireOrganizer(ctx, req.OrganizerId); err != nil {
			return nil, eventAccessError(err)
		}
	} else if req.Status != "" && req.Status != "published" && req.Status != "live" && req.Status != "sold_out" && req.Status != "completed" && req.Status != "cancelled" {
		return nil, status.Error(codes.PermissionDenied, "private event listing is unavailable")
	}
	// ========================================================================
	// CRÍTICO: Solo crear punteros si el valor NO está vacío
	// Si está vacío, se envía nil para que PostgreSQL lo ignore
	// ========================================================================

	// Para eventStatus
	var eventStatus *string
	if req.Status != "" {
		eventStatus = &req.Status
	}

	// Para DateFrom
	var dateFrom *string
	if req.DateFrom != "" {
		dateFrom = &req.DateFrom
	}

	// Para DateTo
	var dateTo *string
	if req.DateTo != "" {
		dateTo = &req.DateTo
	}

	// Para City
	var city *string
	if req.City != "" {
		city = &req.City
	}

	// Para Country
	var country *string
	if req.Country != "" {
		country = &req.Country
	}

	// Para OrganizerID
	var organizerID *string
	if req.OrganizerId != "" {
		organizerID = &req.OrganizerId
	}

	// Para CategoryID
	var categoryID *string
	if req.CategoryId != "" {
		categoryID = &req.CategoryId
	}

	// Para IsFeatured (solo si es true)
	var isFeatured *bool
	if req.IsFeatured {
		isFeatured = &req.IsFeatured
	}

	// Para IsFree (solo si es true)
	var isFree *bool
	if req.IsFree {
		isFree = &req.IsFree
	}

	// Construir filtro SOLO con valores no vacíos
	filter := eventdto.EventFilter{
		PublicOnly:  publicOnly,
		Search:      req.Name,
		Status:      eventStatus,
		DateFrom:    dateFrom,
		DateTo:      dateTo,
		City:        city,
		Country:     country,
		OrganizerID: organizerID,
		CategoryID:  categoryID,
		IsFeatured:  isFeatured, // ✅ nil si es false
		IsFree:      isFree,     // ✅ nil si es false
	}

	// Paginación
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

	// Llamar al servicio
	events, total, err := h.eventService.ListEvents(ctx, filter, pagination)
	if err != nil {
		return nil, status.Error(codes.Internal, "event list unavailable")
	}

	counts, err := h.eventService.ActiveTicketCounts(ctx, events)
	if err != nil {
		return nil, status.Error(codes.Internal, "event ticket counts unavailable")
	}

	// Convertir entidades a protobuf
	pbEvents := make([]*osmi.EventResponse, len(events))
	for i, event := range events {
		pbEvents[i] = h.eventToProto(event, counts[event.ID])
	}

	// Calcular total de páginas
	totalPages := int32(0)
	if pagination.PageSize > 0 {
		totalPages = int32((int(total) + pagination.PageSize - 1) / pagination.PageSize)
	}

	return &osmi.EventListResponse{
		Events:     pbEvents,
		TotalCount: int32(total),
		Page:       int32(pagination.Page),
		PageSize:   int32(pagination.PageSize),
		TotalPages: totalPages,
	}, nil
}

// UpdateEvent actualiza un evento existente
func (h *EventHandler) UpdateEvent(ctx context.Context, req *osmi.UpdateEventRequest) (*osmi.EventResponse, error) {
	if h.eventAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.eventAccess.RequireEventManager(ctx, req.GetPublicId()); err != nil {
		return nil, eventAccessError(err)
	}
	if req.PublicId == "" {
		return nil, status.Error(codes.InvalidArgument, "event public_id is required")
	}

	// Convertir protobuf a DTO
	updateReq := &eventdto.UpdateEventRequest{
		Name:             req.Name,
		Description:      req.Description,
		ShortDescription: req.ShortDescription,
		Status:           req.Status,
		Visibility:       req.Visibility,
		IsFeatured:       req.IsFeatured,
	}

	// Fechas - req.StartDate y req.EndDate son *string
	// Validar con != nil, no con != ""
	if req.StartDate != nil {
		updateReq.StartsAt = req.StartDate
	}
	if req.EndDate != nil {
		updateReq.EndsAt = req.EndDate
	}

	// Conversión de *int32 a *int
	if req.MaxAttendees != nil {
		val := int(*req.MaxAttendees)
		updateReq.MaxAttendees = &val
	}

	if req.AgeRestriction != nil {
		val := int(*req.AgeRestriction)
		updateReq.AgeRestriction = &val
	}

	// Llamar al servicio
	event, err := h.eventService.UpdateEvent(ctx, req.PublicId, updateReq)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "event could not be updated")
	}

	return h.eventWithTicketCount(ctx, event)
}

// ============================================================================
// FUNCIÓN HELPER PARA CONVERSIÓN
// ============================================================================

// eventToProto convierte una entidad Event a protobuf EventResponse
func (h *EventHandler) eventWithTicketCount(ctx context.Context, event *entities.Event) (*osmi.EventResponse, error) {
	counts, err := h.eventService.ActiveTicketCounts(ctx, []*entities.Event{event})
	if err != nil {
		return nil, status.Error(codes.Internal, "event ticket count unavailable")
	}
	return h.eventToProto(event, counts[event.ID]), nil
}

func (h *EventHandler) eventToProto(event *entities.Event, activeTickets int64) *osmi.EventResponse {
	if event == nil {
		return nil
	}

	resp := &osmi.EventResponse{
		PublicId:         event.PublicID,
		Name:             event.Name,
		Description:      helpers.SafeStringPtr(event.Description),
		ShortDescription: helpers.SafeStringPtr(event.ShortDescription),
		StartDate:        event.StartsAt.Format(time.RFC3339),
		EndDate:          event.EndsAt.Format(time.RFC3339),
		Location:         helpers.SafeStringPtr(event.VenueName),
		VenueDetails:     helpers.SafeStringPtr(event.AddressFull),
		Category:         "",
		Tags:             []string{},
		IsActive:         event.Status != "cancelled" && event.Status != "archived",
		IsPublished:      event.Status == "published" || event.Status == "live",
		Status:           event.Status,
		ImageUrl:         helpers.SafeStringPtr(event.CoverImageURL),
		BannerUrl:        helpers.SafeStringPtr(event.BannerImageURL),
		CreatedAt:        timestamppb.New(event.CreatedAt),
		UpdatedAt:        timestamppb.New(event.UpdatedAt),
	}

	if event.Tags != nil {
		resp.Tags = *event.Tags
	}

	if event.MaxAttendees != nil {
		resp.MaxAttendees = int32(*event.MaxAttendees)
	}

	if event.Latitude != nil {
		resp.Latitude = *event.Latitude
	}
	if event.Longitude != nil {
		resp.Longitude = *event.Longitude
	}

	if activeTickets > 1<<31-1 {
		activeTickets = 1<<31 - 1
	}
	resp.TicketsSold = int32(activeTickets)

	return resp
}
