package grpc

import (
	"context"
	"errors"

	pb "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (h *Handler) SetGuestPurchaseRecovery(service *services.GuestPurchaseRecovery) {
	h.guestRecovery = service
}

func guestPurchaseError(err error) error {
	switch {
	case errors.Is(err, services.ErrGuestRecoveryDenied):
		return status.Error(codes.FailedPrecondition, "code unavailable")
	case errors.Is(err, services.ErrGuestRecoverySession):
		return status.Error(codes.Unauthenticated, "guest session unavailable")
	case errors.Is(err, services.ErrGuestRecoveryTicket):
		return status.Error(codes.NotFound, "ticket unavailable")
	case errors.Is(err, services.ErrGuestRecoveryInput):
		return status.Error(codes.InvalidArgument, "invalid request")
	default:
		return status.Error(codes.Unavailable, "guest recovery unavailable")
	}
}

func (h *Handler) StartGuestPurchaseRecovery(ctx context.Context, req *pb.StartGuestPurchaseRecoveryRequest) (*pb.Empty, error) {
	if h.guestRecovery == nil {
		return nil, guestPurchaseError(nil)
	}
	if err := h.guestRecovery.Start(ctx, req.GetEmail()); err != nil {
		return nil, guestPurchaseError(err)
	}
	return &pb.Empty{}, nil
}

func (h *Handler) VerifyGuestPurchaseRecovery(ctx context.Context, req *pb.VerifyGuestPurchaseRecoveryRequest) (*pb.GuestPurchaseRecoverySession, error) {
	if h.guestRecovery == nil {
		return nil, guestPurchaseError(nil)
	}
	token, err := h.guestRecovery.Verify(ctx, req.GetEmail(), req.GetCode())
	if err != nil {
		return nil, guestPurchaseError(err)
	}
	return &pb.GuestPurchaseRecoverySession{AccessToken: token, ExpiresInSeconds: services.GuestRecoverySessionSeconds}, nil
}

func (h *Handler) ListRecoveredTickets(ctx context.Context, req *pb.ListRecoveredTicketsRequest) (*pb.RecoveredTicketsResponse, error) {
	if h.guestRecovery == nil {
		return nil, guestPurchaseError(nil)
	}
	tickets, cursor, remaining, err := h.guestRecovery.Read(ctx, req.GetAccessToken(), req.GetCursor(), false)
	if err != nil {
		return nil, guestPurchaseError(err)
	}
	out := &pb.RecoveredTicketsResponse{NextCursor: cursor, RemainingSeconds: remaining, Tickets: make([]*pb.RecoveredTicketSummary, 0, len(tickets))}
	for _, item := range tickets {
		out.Tickets = append(out.Tickets, &pb.RecoveredTicketSummary{OrderId: item.OrderID, Ticket: h.ticketHandler.ticketToProto(item.Ticket)})
	}
	return out, nil
}

func (h *Handler) ReadRecoveredTicket(ctx context.Context, req *pb.ReadRecoveredTicketRequest) (*pb.TicketResponse, error) {
	if h.guestRecovery == nil {
		return nil, guestPurchaseError(nil)
	}
	tickets, _, _, err := h.guestRecovery.Read(ctx, req.GetAccessToken(), req.GetTicketId(), true)
	if err != nil {
		return nil, guestPurchaseError(err)
	}
	ticket := tickets[0].Ticket
	return withPrivateTicketQR(h.ticketHandler.ticketToProto(ticket), ticket, false)
}

func (h *Handler) EndGuestPurchaseRecovery(ctx context.Context, req *pb.EndGuestPurchaseRecoveryRequest) (*pb.Empty, error) {
	if h.guestRecovery == nil {
		return nil, guestPurchaseError(nil)
	}
	if err := h.guestRecovery.End(ctx, req.GetAccessToken()); err != nil {
		return nil, guestPurchaseError(err)
	}
	return &pb.Empty{}, nil
}
