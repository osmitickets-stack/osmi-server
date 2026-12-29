package grpc

import (
	"context"
	"errors"

	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type buyerAuthorizer interface {
	RequireAuthenticated(context.Context) error
	RequireSuperuser(context.Context) error
	CurrentCustomerID(context.Context) (int64, error)
	RequireTicketOwner(context.Context, *entities.Ticket) (int64, error)
	RequireCustomerOwner(context.Context, *entities.Customer) error
	RequireOrderAccess(context.Context, string, string) error
}

type eventAuthorizer interface {
	ApprovedOrganizerIDs(context.Context) ([]string, error)
	RequireSuperuser(context.Context) error
	RequireOrganizer(context.Context, string) error
	RequireEventManager(context.Context, string) error
	RequirePublicEventOrManager(context.Context, string) error
}

func eventAccessError(err error) error {
	if errors.Is(err, services.ErrBuyerAuthenticationRequired) {
		return status.Error(codes.Unauthenticated, "authentication required")
	}
	if errors.Is(err, services.ErrBuyerAccessDenied) {
		return status.Error(codes.PermissionDenied, "event management permission required")
	}
	return status.Error(codes.Internal, "authorization unavailable")
}

func publicEventReadError(err error) error {
	switch {
	case errors.Is(err, repository.ErrEventNotFound),
		errors.Is(err, services.ErrBuyerAccessDenied),
		errors.Is(err, services.ErrBuyerAuthenticationRequired):
		return status.Error(codes.NotFound, "event not found")
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "event temporarily unavailable")
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "request canceled")
	default:
		return status.Error(codes.Internal, "event data unavailable")
	}
}

// All private record checks return the same NotFound result for an absent or
// foreign record, avoiding an identifier enumeration oracle.
func privateAccessError(err error) error {
	if errors.Is(err, services.ErrBuyerAuthenticationRequired) {
		return status.Error(codes.Unauthenticated, "authentication required")
	}
	if errors.Is(err, services.ErrBuyerAccessDenied) {
		return status.Error(codes.NotFound, "record not found")
	}
	return status.Error(codes.Internal, "authorization unavailable")
}

func adminAccessError(err error) error {
	if errors.Is(err, services.ErrBuyerAuthenticationRequired) {
		return status.Error(codes.Unauthenticated, "authentication required")
	}
	if errors.Is(err, services.ErrBuyerAccessDenied) {
		return status.Error(codes.PermissionDenied, "administrator permission required")
	}
	return status.Error(codes.Internal, "authorization unavailable")
}
