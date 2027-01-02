package grpc

import (
	"context"
	"errors"

	osmi "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func (h *Handler) SetOrganizerApplications(organizers *services.OrganizerService, access *services.BuyerAuthorizationService) {
	h.organizerService, h.organizerAccess = organizers, access
}

func (h *Handler) organizerActor(ctx context.Context, admin bool) (int64, error) {
	if h.organizerService == nil || h.organizerAccess == nil {
		return 0, status.Error(codes.Unimplemented, "organizer applications are unavailable")
	}
	id, err := h.organizerAccess.OrganizerApplicationActor(ctx, admin)
	return id, organizerApplicationError(err)
}

func (h *Handler) ApplyOrganizer(ctx context.Context, req *osmi.ApplyOrganizerRequest) (*osmi.OrganizerApplication, error) {
	id, err := h.organizerActor(ctx, false)
	if err != nil {
		return nil, err
	}
	o, err := h.organizerService.Apply(ctx, id, req.GetName())
	return organizerApplicationResponse(o), organizerApplicationError(err)
}

func (h *Handler) GetMyOrganizerApplication(ctx context.Context, _ *osmi.Empty) (*osmi.MyOrganizerApplicationResponse, error) {
	id, err := h.organizerActor(ctx, false)
	if err != nil {
		return nil, err
	}
	o, err := h.organizerService.MyApplication(ctx, id)
	if err != nil {
		return nil, organizerApplicationError(err)
	}
	return &osmi.MyOrganizerApplicationResponse{Application: organizerApplicationResponse(o)}, nil
}

func (h *Handler) ListOrganizerApplications(ctx context.Context, _ *osmi.Empty) (*osmi.OrganizerApplicationsResponse, error) {
	if _, err := h.organizerActor(ctx, true); err != nil {
		return nil, err
	}
	applications, err := h.organizerService.PendingApplications(ctx)
	if err != nil {
		return nil, organizerApplicationError(err)
	}
	res := &osmi.OrganizerApplicationsResponse{Organizers: make([]*osmi.OrganizerApplication, 0, len(applications))}
	for _, o := range applications {
		res.Organizers = append(res.Organizers, organizerApplicationResponse(o))
	}
	return res, nil
}

func (h *Handler) ReviewOrganizerApplication(ctx context.Context, req *osmi.ReviewOrganizerApplicationRequest) (*osmi.OrganizerApplication, error) {
	id, err := h.organizerActor(ctx, true)
	if err != nil {
		return nil, err
	}
	o, err := h.organizerService.Review(ctx, req.GetPublicUuid(), id, req.GetApprovalStatus(), req.GetIdentityVerified())
	return organizerApplicationResponse(o), organizerApplicationError(err)
}

func organizerApplicationResponse(o *entities.Organizer) *osmi.OrganizerApplication {
	if o == nil {
		return nil
	}
	return &osmi.OrganizerApplication{
		PublicUuid: o.PublicID, Name: o.Name, ContactEmail: o.ContactEmail,
		ApprovalStatus: o.ApprovalStatus, IsActive: o.IsActive, IsVerified: o.IsVerifiedField,
		VerificationStatus: o.VerificationStatus, CreatedAt: timestamppb.New(o.CreatedAt),
	}
}

func organizerApplicationError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, services.ErrBuyerAuthenticationRequired):
		return status.Error(codes.Unauthenticated, "authentication required")
	case errors.Is(err, services.ErrBuyerAccessDenied), errors.Is(err, repository.ErrOrganizerApplicantUnavailable):
		return status.Error(codes.PermissionDenied, "organizer application access denied")
	case errors.Is(err, services.ErrOrganizerApplicationName), errors.Is(err, services.ErrOrganizerApplicationReview),
		errors.Is(err, services.ErrOrganizerPublicIDRequired):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, repository.ErrOrganizerApplicationExists):
		return status.Error(codes.AlreadyExists, "organizer application already exists")
	case errors.Is(err, repository.ErrOrganizerApplicationNotPending):
		return status.Error(codes.FailedPrecondition, "organizer application is not pending")
	default:
		return status.Error(codes.Internal, "organizer application operation failed")
	}
}
