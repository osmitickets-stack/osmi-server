package grpc

import (
	"context"

	osmi "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// TicketRefundHandler exposes only public identifiers. Service methods enforce
// ownership and active administrator authorization again at the database edge.
type TicketRefundHandler struct {
	service *services.TicketRefundRequestService
}

func NewTicketRefundHandler(service *services.TicketRefundRequestService) *TicketRefundHandler {
	return &TicketRefundHandler{service: service}
}

func (h *Handler) SubmitTicketRefund(ctx context.Context, req *osmi.SubmitTicketRefundRequest) (*osmi.TicketRefundResponse, error) {
	if h.refundHandler == nil || h.refundHandler.service == nil {
		return nil, status.Error(codes.Unavailable, "ticket refunds are unavailable")
	}
	folio, _, err := h.refundHandler.service.Submit(ctx, req.GetOrderId(), req.GetCheckoutProof(), req.GetTicketIds(), req.GetReasonCode())
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "refund request is unavailable")
	}
	view, err := h.refundHandler.service.Get(ctx, folio, req.GetCheckoutProof())
	if err != nil {
		return nil, status.Error(codes.Internal, "refund request receipt is unavailable")
	}
	return ticketRefundResponse(view), nil
}

func (h *Handler) GetTicketRefund(ctx context.Context, req *osmi.GetTicketRefundRequest) (*osmi.TicketRefundResponse, error) {
	if h.refundHandler == nil || h.refundHandler.service == nil {
		return nil, status.Error(codes.Unavailable, "ticket refunds are unavailable")
	}
	view, err := h.refundHandler.service.GetWithGuestToken(ctx, req.GetFolio(), req.GetCheckoutProof(), req.GetGuestAccessToken())
	if err != nil {
		view, err = h.refundHandler.service.GetForAdmin(ctx, req.GetFolio())
		if err != nil {
			return nil, status.Error(codes.NotFound, "refund request is unavailable")
		}
	}
	return ticketRefundResponse(view), nil
}

func (h *Handler) StartRefundGuestAccess(ctx context.Context, req *osmi.StartRefundGuestAccessRequest) (*osmi.Empty, error) {
	if h.refundHandler == nil || h.refundHandler.service == nil {
		return nil, status.Error(codes.Unavailable, "ticket refunds are unavailable")
	}
	if err := h.refundHandler.service.StartGuestAccess(ctx, req.GetFolio(), req.GetEmail()); err != nil {
		return nil, status.Error(codes.Unavailable, "guest access is unavailable")
	}
	// Identical response for an unknown folio, wrong email or queued challenge.
	return &osmi.Empty{}, nil
}

func (h *Handler) VerifyRefundGuestAccess(ctx context.Context, req *osmi.VerifyRefundGuestAccessRequest) (*osmi.VerifyRefundGuestAccessResponse, error) {
	if h.refundHandler == nil || h.refundHandler.service == nil {
		return nil, status.Error(codes.Unavailable, "ticket refunds are unavailable")
	}
	token, err := h.refundHandler.service.VerifyGuestAccess(ctx, req.GetFolio(), req.GetCode())
	if err != nil {
		return nil, status.Error(codes.NotFound, "guest access is unavailable")
	}
	return &osmi.VerifyRefundGuestAccessResponse{AccessToken: token}, nil
}

func (h *Handler) ListRefundEligibleTickets(ctx context.Context, req *osmi.ListRefundEligibleTicketsRequest) (*osmi.ListRefundEligibleTicketsResponse, error) {
	if h.refundHandler == nil || h.refundHandler.service == nil {
		return nil, status.Error(codes.Unavailable, "ticket refunds are unavailable")
	}
	page, size := int(req.GetPage()), int(req.GetPageSize())
	if page == 0 {
		page = 1
	}
	if size == 0 {
		size = 20
	}
	items, nextPage, err := h.refundHandler.service.ListEligible(ctx, req.GetOrderId(), req.GetCheckoutProof(), page, size)
	if err != nil {
		return nil, status.Error(codes.NotFound, "eligible tickets are unavailable")
	}
	response := &osmi.ListRefundEligibleTicketsResponse{NextPage: int32(nextPage)}
	for _, item := range items {
		response.Tickets = append(response.Tickets, &osmi.RefundEligibleTicket{
			TicketId: item.TicketID, OrderId: item.OrderID, EventName: item.EventName,
			EventStatus: item.EventStatus, EventEndsAt: timestamppb.New(item.EventEndsAt),
			Currency: item.Currency, PaidMinor: item.PaidMinor,
			VoluntaryAvailable: item.VoluntaryAvailable,
		})
	}
	return response, nil
}

func (h *Handler) ApproveTicketRefund(ctx context.Context, req *osmi.ApproveTicketRefundRequest) (*osmi.TicketRefundResponse, error) {
	if h.refundHandler == nil || h.refundHandler.service == nil {
		return nil, status.Error(codes.Unavailable, "ticket refunds are unavailable")
	}
	if err := h.refundHandler.service.Approve(ctx, req.GetFolio(), req.GetEconomicResponsibility()); err != nil {
		return nil, status.Error(codes.FailedPrecondition, "refund approval is unavailable")
	}
	view, err := h.refundHandler.service.GetForAdmin(ctx, req.GetFolio())
	if err != nil {
		return nil, status.Error(codes.Internal, "refund approval receipt is unavailable")
	}
	return ticketRefundResponse(view), nil
}

func (h *Handler) RejectTicketRefund(ctx context.Context, req *osmi.RejectTicketRefundRequest) (*osmi.TicketRefundResponse, error) {
	if h.refundHandler == nil || h.refundHandler.service == nil {
		return nil, status.Error(codes.Unavailable, "ticket refunds are unavailable")
	}
	if err := h.refundHandler.service.Reject(ctx, req.GetFolio(), req.GetExplanation()); err != nil {
		return nil, status.Error(codes.FailedPrecondition, "refund rejection is unavailable")
	}
	view, err := h.refundHandler.service.GetForAdmin(ctx, req.GetFolio())
	if err != nil {
		return nil, status.Error(codes.Internal, "refund rejection receipt is unavailable")
	}
	return ticketRefundResponse(view), nil
}

func (h *Handler) ProcessTicketRefund(ctx context.Context, req *osmi.ProcessTicketRefundRequest) (*osmi.TicketRefundResponse, error) {
	if h.refundHandler == nil || h.refundHandler.service == nil {
		return nil, status.Error(codes.Unavailable, "ticket refunds are unavailable")
	}
	if err := h.refundHandler.service.ExecuteProviderRefund(ctx, req.GetFolio()); err != nil {
		// A network timeout can follow provider acceptance. Preserve the hold and
		// tell the operator to reconcile the same folio before another action.
		return nil, status.Error(codes.FailedPrecondition, "refund outcome requires reconciliation")
	}
	view, err := h.refundHandler.service.GetForAdmin(ctx, req.GetFolio())
	if err != nil {
		return nil, status.Error(codes.Internal, "refund status is unavailable")
	}
	return ticketRefundResponse(view), nil
}

func (h *Handler) ListTicketRefundQueue(ctx context.Context, req *osmi.ListTicketRefundQueueRequest) (*osmi.ListTicketRefundQueueResponse, error) {
	if h.refundHandler == nil || h.refundHandler.service == nil {
		return nil, status.Error(codes.Unavailable, "ticket refunds are unavailable")
	}
	page, size := int(req.GetPage()), int(req.GetPageSize())
	if page == 0 {
		page = 1
	}
	if size == 0 {
		size = 20
	}
	queue, err := h.refundHandler.service.ListAdminQueue(ctx, page, size)
	if err != nil {
		return nil, status.Error(codes.PermissionDenied, "refund queue is unavailable")
	}
	result := &osmi.ListTicketRefundQueueResponse{
		NextRequestPage: int32(queue.NextRequestPage), NextExceptionPage: int32(queue.NextExceptionPage),
		OpenReviewCases: queue.OpenReviewCases, OverdueReviewCases: queue.OverdueReviewCases,
		UnassignedReviewCases: queue.UnassignedReviewCases,
	}
	for _, item := range queue.Requests {
		entry := &osmi.RefundQueueRequest{Folio: item.Folio, OrderId: item.OrderID, Status: item.Status,
			RequestedMinor: item.RequestedMinor, Currency: item.Currency, TicketCount: item.TicketCount,
			RequestedAt: timestamppb.New(item.RequestedAt)}
		if item.ProcessingAt != nil {
			entry.ProcessingAt = timestamppb.New(*item.ProcessingAt)
		}
		entry.ReviewOwner = item.ReviewOwner
		entry.ReviewOverdue = item.ReviewOverdue
		if item.ReviewDueAt != nil {
			entry.ReviewDueAt = timestamppb.New(*item.ReviewDueAt)
		}
		result.Requests = append(result.Requests, entry)
	}
	for _, item := range queue.Exceptions {
		result.Exceptions = append(result.Exceptions, &osmi.RefundQueueException{
			ProviderRefundId: item.ProviderRefundID, OrderId: item.OrderID,
			ProviderStatus: item.ProviderStatus, AmountMinor: item.AmountMinor,
			Currency: item.Currency, CreatedAt: timestamppb.New(item.CreatedAt),
			ReviewOwner: item.ReviewOwner, ReviewOverdue: item.ReviewOverdue,
		})
		if item.ReviewDueAt != nil {
			result.Exceptions[len(result.Exceptions)-1].ReviewDueAt = timestamppb.New(*item.ReviewDueAt)
		}
	}
	return result, nil
}

func (h *Handler) ResolveExternalTicketRefund(ctx context.Context, req *osmi.ResolveExternalTicketRefundRequest) (*osmi.Empty, error) {
	if h.refundHandler == nil || h.refundHandler.service == nil {
		return nil, status.Error(codes.Unavailable, "ticket refunds are unavailable")
	}
	if err := h.refundHandler.service.ResolveExternalRefund(ctx, req.GetProviderRefundId(), req.GetTicketIds(), req.GetExplanation()); err != nil {
		return nil, status.Error(codes.FailedPrecondition, "refund requires verified review")
	}
	return &osmi.Empty{}, nil
}

func (h *Handler) ClaimExternalTicketRefundReview(ctx context.Context, req *osmi.ClaimExternalTicketRefundReviewRequest) (*osmi.Empty, error) {
	if h.refundHandler == nil || h.refundHandler.service == nil {
		return nil, status.Error(codes.Unavailable, "ticket refunds are unavailable")
	}
	if err := h.refundHandler.service.ClaimExternalRefundReview(ctx, req.GetProviderRefundId(), req.GetReason()); err != nil {
		return nil, status.Error(codes.FailedPrecondition, "refund review assignment is unavailable")
	}
	return &osmi.Empty{}, nil
}

func (h *Handler) ResolveLinkedTicketRefund(ctx context.Context, req *osmi.ResolveLinkedTicketRefundRequest) (*osmi.TicketRefundResponse, error) {
	if h.refundHandler == nil || h.refundHandler.service == nil {
		return nil, status.Error(codes.Unavailable, "ticket refunds are unavailable")
	}
	if err := h.refundHandler.service.ResolveLinkedRefund(ctx, req.GetFolio(), req.GetExplanation()); err != nil {
		return nil, status.Error(codes.FailedPrecondition, "refund outcome remains under review")
	}
	view, err := h.refundHandler.service.GetForAdmin(ctx, req.GetFolio())
	if err != nil {
		return nil, status.Error(codes.Internal, "refund status is unavailable")
	}
	return ticketRefundResponse(view), nil
}

func ticketRefundResponse(view *services.TicketRefundView) *osmi.TicketRefundResponse {
	result := &osmi.TicketRefundResponse{
		Folio: view.Folio, OrderId: view.OrderID, ReasonCode: view.Reason,
		Status: view.Status, RequestedMinor: view.RequestedMinor,
		ApprovedMinor: view.ApprovedMinor, Currency: view.Currency,
		RejectionReason: view.RejectionReason, RequestedAt: timestamppb.New(view.RequestedAt),
	}
	if view.ApprovedAt != nil {
		result.ApprovedAt = timestamppb.New(*view.ApprovedAt)
	}
	if view.CompletedAt != nil {
		result.CompletedAt = timestamppb.New(*view.CompletedAt)
	}
	for _, item := range view.Tickets {
		result.Tickets = append(result.Tickets, &osmi.TicketRefundItem{TicketId: item.TicketID, AmountMinor: item.AmountMinor})
	}
	for _, event := range view.History {
		result.History = append(result.History, &osmi.TicketRefundStatusEvent{Status: event.Status, ChangedAt: timestamppb.New(event.ChangedAt)})
	}
	return result
}
