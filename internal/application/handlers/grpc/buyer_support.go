package grpc

import (
	"context"
	"errors"

	pb "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (h *Handler) SetBuyerSupport(service *services.BuyerSupport) {
	h.buyerSupport = service
}

func supportError(err error) error {
	switch {
	case errors.Is(err, services.ErrBuyerSupportInput):
		return status.Error(codes.InvalidArgument, "invalid support request")
	case errors.Is(err, services.ErrBuyerSupportDenied):
		return status.Error(codes.PermissionDenied, "support operation unavailable")
	case errors.Is(err, services.ErrBuyerSupportUnverified):
		return status.Error(codes.FailedPrecondition, "support verification unavailable")
	default:
		return status.Error(codes.Unavailable, "support temporarily unavailable")
	}
}

func (h *Handler) StartBuyerSupport(ctx context.Context, in *pb.StartBuyerSupportRequest) (*pb.BuyerSupportCase, error) {
	if h.buyerSupport == nil {
		return nil, supportError(nil)
	}
	out, err := h.buyerSupport.Start(ctx, in.GetReason(), in.GetOrderHint(), in.GetPurchaseDay(), in.GetAmountHintMinor(), in.GetEventSoon())
	if err != nil {
		return nil, supportError(err)
	}
	return supportCase(out), nil
}

func (h *Handler) ReadBuyerSupport(ctx context.Context, in *pb.BuyerSupportReceipt) (*pb.BuyerSupportCase, error) {
	if h.buyerSupport == nil {
		return nil, supportError(nil)
	}
	out, err := h.buyerSupport.Read(ctx, in.GetReceipt())
	if err != nil {
		return nil, supportError(err)
	}
	return supportCase(out), nil
}

func supportCase(in services.BuyerSupportCase) *pb.BuyerSupportCase {
	return &pb.BuyerSupportCase{Folio: in.Folio, State: in.State, Outcome: in.Outcome, Receipt: in.Receipt,
		ContactUnavailable: in.ContactUnavailable, ExpiresInSeconds: in.ExpiresInSeconds,
		MeetingStartsAt: in.MeetingStartsAt, MeetingEndsAt: in.MeetingEndsAt, MeetingUrl: in.MeetingURL}
}

func (h *Handler) RequestBuyerSupportContact(ctx context.Context, in *pb.RequestBuyerSupportContactRequest) (*pb.Empty, error) {
	if h.buyerSupport == nil {
		return nil, supportError(nil)
	}
	if err := h.buyerSupport.RequestContact(ctx, in.GetReceipt(), in.GetEmail()); err != nil {
		return nil, supportError(err)
	}
	return &pb.Empty{}, nil
}

func (h *Handler) VerifyBuyerSupportContact(ctx context.Context, in *pb.VerifyBuyerSupportContactRequest) (*pb.GuestPurchaseRecoverySession, error) {
	if h.buyerSupport == nil {
		return nil, supportError(nil)
	}
	token, err := h.buyerSupport.VerifyContact(ctx, in.GetReceipt(), in.GetCode())
	if err != nil {
		return nil, supportError(err)
	}
	return &pb.GuestPurchaseRecoverySession{AccessToken: token, ExpiresInSeconds: services.GuestRecoverySessionSeconds}, nil
}

func (h *Handler) ListBuyerSupport(ctx context.Context, in *pb.ListBuyerSupportRequest) (*pb.BuyerSupportQueue, error) {
	if h.buyerSupport == nil {
		return nil, supportError(nil)
	}
	items, next, approve, err := h.buyerSupport.Queue(ctx, in.GetPage(), in.GetIncludeClosed())
	if err != nil {
		return nil, supportError(err)
	}
	out := &pb.BuyerSupportQueue{NextPage: next, CanApprove: approve}
	for _, item := range items {
		view := &pb.BuyerSupportReview{
			Folio: item.Folio, State: item.State, Reason: item.Reason, OrderHint: item.OrderHint, PurchaseDay: item.PurchaseDay,
			AmountHintMinor: item.AmountHintMinor, EventSoonReported: item.EventSoonReported, OpenedAt: item.OpenedAt,
			UpdatedAt: item.UpdatedAt, AssignedToMe: item.AssignedToMe, OrderId: item.OrderID, PaymentState: item.PaymentState,
			DeliveryState: item.DeliveryState, EarliestEvent: item.EarliestEvent, TicketIds: item.TicketIDs,
			EvidenceRef: item.EvidenceRef, Relation: item.Relation, Owner: item.Owner,
			ReviewRef: item.ReviewRef, MeetingStartsAt: item.MeetingStartsAt, CandidateOrderIds: item.CandidateOrderIDs, Escalated: item.Escalated,
		}
		for _, entry := range item.Audit {
			view.Audit = append(view.Audit, &pb.BuyerSupportAudit{Actor: entry.Actor, Action: entry.Action, Reason: entry.Reason, OccurredAt: entry.OccurredAt,
				MeetingAt: entry.MeetingAt, EvidenceCategories: entry.EvidenceCategories, AssignedTo: entry.AssignedTo})
		}
		out.Cases = append(out.Cases, view)
	}
	return out, nil
}

func (h *Handler) DecideBuyerSupport(ctx context.Context, in *pb.DecideBuyerSupportRequest) (*pb.Empty, error) {
	if h.buyerSupport == nil {
		return nil, supportError(nil)
	}
	err := h.buyerSupport.Decide(ctx, services.BuyerSupportDecision{Folio: in.GetFolio(), Action: in.GetAction(),
		OrderID: in.GetOrderId(), TicketIDs: in.GetTicketIds(), EvidenceRef: in.GetEvidenceRef(), Relation: in.GetRelation(), Outcome: in.GetOutcome(),
		MeetingStartsAt: in.GetMeetingStartsAt(), MeetingURL: in.GetMeetingUrl(), EvidenceCategories: in.GetEvidenceCategories(),
		AssigneeID: in.GetAssigneeId()})
	if err != nil {
		return nil, supportError(err)
	}
	return &pb.Empty{}, nil
}
