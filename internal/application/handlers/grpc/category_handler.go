package grpc

import (
	"context"
	"strings"

	osmi "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	categorydto "github.com/osmitickets-stack/osmi-server/internal/api/dto/category"
	"github.com/osmitickets-stack/osmi-server/internal/api/helpers"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type CategoryHandler struct {
	osmi.UnimplementedOsmiServiceServer
	categoryService *services.CategoryService
	eventAccess     eventAuthorizer
}

func (h *CategoryHandler) SetEventAuthorization(access eventAuthorizer) { h.eventAccess = access }

func NewCategoryHandler(categoryService *services.CategoryService) *CategoryHandler {
	return &CategoryHandler{
		categoryService: categoryService,
	}
}

// CreateCategory maneja la creación de una nueva categoría para un evento
func (h *CategoryHandler) CreateCategory(ctx context.Context, req *osmi.CreateCategoryRequest) (*osmi.CategoryResponse, error) {
	if h.eventAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.eventAccess.RequireEventManager(ctx, req.GetEventId()); err != nil {
		return nil, eventAccessError(err)
	}
	// Validaciones básicas
	if req.Name == "" {
		return nil, status.Error(codes.InvalidArgument, "name is required")
	}
	if req.EventId == "" {
		return nil, status.Error(codes.InvalidArgument, "event_id is required")
	}

	// Generar slug a partir del nombre
	slug := generateSlug(req.Name)

	// Valores por defecto
	isActive := true
	isFeatured := false
	sortOrder := 0

	// 🔥 CREAR DTO CON EVENT_ID
	createReq := &categorydto.CreateCategoryRequest{
		EventID:     req.EventId, // 🔥 NUEVO - obligatorio
		Name:        req.Name,
		Slug:        slug,
		Description: req.Description,
		Icon:        "",
		ColorHex:    "#3498db",
		ParentID:    nil,
		IsActive:    &isActive,
		IsFeatured:  &isFeatured,
		SortOrder:   &sortOrder,
	}

	// Llamar al servicio - AHORA CREA LA CATEGORÍA DIRECTAMENTE CON EL EVENTO
	category, err := h.categoryService.CreateCategory(ctx, createReq)
	if err != nil {
		return nil, status.Error(codes.Internal, "category creation failed")
	}

	// ❌ ELIMINADO: AddEventToCategory - ya no es necesario porque la categoría ya tiene event_id

	return h.categoryToResponse(category, req.EventId), nil
}

// GetEventCategories obtiene las categorías de un evento
func (h *CategoryHandler) GetEventCategories(ctx context.Context, req *osmi.GetEventCategoriesRequest) (*osmi.CategoryListResponse, error) {
	if req.PublicId == "" {
		return nil, status.Error(codes.InvalidArgument, "event public_id is required")
	}
	if h.eventAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.eventAccess.RequirePublicEventOrManager(ctx, req.PublicId); err != nil {
		return nil, publicEventReadError(err)
	}

	// 🔥 USAR EL NUEVO MÉTODO DEL SERVICIO
	categories, err := h.categoryService.GetCategoriesByEvent(ctx, req.PublicId, nil)
	if err != nil {
		return nil, publicEventReadError(err)
	}

	// Convertir a respuesta
	pbCategories := make([]*osmi.CategoryResponse, len(categories))
	for i, category := range categories {
		pbCategories[i] = h.categoryToResponse(category, req.PublicId)
	}

	return &osmi.CategoryListResponse{
		Categories:    pbCategories,
		EventName:     "",
		EventPublicId: req.PublicId,
	}, nil
}

// categoryToResponse convierte una entidad Category a proto CategoryResponse
func (h *CategoryHandler) categoryToResponse(category *entities.Category, eventID string) *osmi.CategoryResponse {
	resp := &osmi.CategoryResponse{
		PublicId:    category.PublicID,
		EventId:     eventID,
		Name:        category.Name,
		Description: helpers.SafeStringPtr(category.Description),
		IsActive:    category.IsActive,
		CreatedAt:   timestamppb.New(category.CreatedAt),
		UpdatedAt:   timestamppb.New(category.UpdatedAt),
	}
	return resp
}

// generateSlug genera un slug simple
func generateSlug(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, " ", "-"))
}
