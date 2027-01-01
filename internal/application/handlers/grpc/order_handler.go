package grpc

import (
	"context"
	"errors"

	osmi "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	orderdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/order"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type OrderHandler struct {
	osmi.UnimplementedOsmiServiceServer
	orderService *services.OrderService
}

func NewOrderHandler(orderService *services.OrderService) *OrderHandler {
	return &OrderHandler{
		orderService: orderService,
	}
}

func (h *OrderHandler) CreateOrder(ctx context.Context, req *osmi.CreateOrderRequest) (*osmi.OrderResponse, error) {
	if req == nil || req.CustomerEmail == "" {
		return nil, status.Error(codes.InvalidArgument, "customer_email is required")
	}
	if len(req.Items) == 0 {
		return nil, status.Error(codes.InvalidArgument, "at least one item is required")
	}

	// 🔥 Convertir proto items a DTO items
	items := make([]orderdto.CreateOrderItemRequest, len(req.Items))
	for i, item := range req.Items {
		items[i] = orderdto.CreateOrderItemRequest{
			TicketTypeID: item.TicketTypeId,
			Quantity:     int(item.Quantity),
		}
	}

	createReq := &orderdto.CreateOrderRequest{
		CheckoutPolicyVersion: req.GetCheckoutPolicyVersion(),
		CheckoutTermsAccepted: req.GetCheckoutTermsAccepted(),
		CheckoutAttemptID:     req.GetCheckoutAttemptId(),
		CheckoutProof:         req.GetCheckoutProof(),
		CheckoutRecoveryKey:   req.GetCheckoutRecoveryKey(),
		CustomerID:            req.CustomerId,
		CustomerEmail:         req.CustomerEmail,
		CustomerName:          req.CustomerName,
		Items:                 items,
	}

	order, tickets, err := h.orderService.CreateOrder(ctx, createReq)
	switch {
	case errors.Is(err, services.ErrCheckoutPilotClosed):
		return nil, status.Error(codes.Unavailable, "checkout temporarily unavailable")
	case errors.Is(err, services.ErrCheckoutPilotDenied):
		return nil, status.Error(codes.PermissionDenied, "checkout admission unavailable")
	case errors.Is(err, services.ErrCheckoutPilotScope):
		return nil, status.Error(codes.FailedPrecondition, "order is outside the authorized checkout scope")
	}
	if errors.Is(err, services.ErrCheckoutAcceptanceRequired) {
		return nil, status.Error(codes.FailedPrecondition, "checkout terms acceptance is required")
	}
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "order unavailable; check ticket availability and account details")
	}

	pbTickets := make([]*osmi.TicketResponse, len(tickets))
	for i, t := range tickets {
		pbTickets[i] = &osmi.TicketResponse{
			TicketId: t.PublicID,
			Status:   t.Status,
			Price:    t.FinalPrice,
		}
	}

	return &osmi.OrderResponse{
		PublicId:      order.PublicID,
		CheckoutProof: order.CheckoutProof,
		Status:        order.Status,
		TotalAmount:   order.TotalAmount,
		Currency:      order.Currency,
		Tickets:       pbTickets,
		CreatedAt:     timestamppb.New(order.CreatedAt),
	}, nil
}

func (h *OrderHandler) CheckCheckoutAttemptRelease(ctx context.Context, req *osmi.CheckCheckoutAttemptReleaseRequest) (*osmi.CheckCheckoutAttemptReleaseResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "checkout attempt is required")
	}
	safe, err := h.orderService.CheckCheckoutAttemptRelease(ctx, req.GetCheckoutAttemptId(), req.GetCheckoutRecoveryKey())
	if err != nil {
		return nil, status.Error(codes.Internal, "checkout status unavailable")
	}
	return &osmi.CheckCheckoutAttemptReleaseResponse{SafeToStartNew: safe}, nil
}
