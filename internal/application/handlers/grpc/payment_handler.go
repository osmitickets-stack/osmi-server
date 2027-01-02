// internal/application/handlers/grpc/payment_handler.go
package grpc

import (
	"context"
	"errors"

	osmi "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	paymentdto "github.com/osmitickets-stack/osmi-server/internal/api/dto/payment"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type PaymentHandler struct {
	osmi.UnimplementedOsmiServiceServer
	paymentService *services.PaymentService
	buyerAccess    buyerAuthorizer
}

func (h *PaymentHandler) SetBuyerAuthorization(access buyerAuthorizer) { h.buyerAccess = access }

func NewPaymentHandler(paymentService *services.PaymentService) *PaymentHandler {
	return &PaymentHandler{
		paymentService: paymentService,
	}
}

// CreatePayment crea un nuevo pago usando TU DTO existente
func (h *PaymentHandler) CreatePayment(ctx context.Context, req *osmi.CreatePaymentRequest) (*osmi.PaymentProcessingResponse, error) {
	if h.buyerAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.buyerAccess.RequireSuperuser(ctx); err != nil {
		return nil, adminAccessError(err)
	}
	if req.OrderId == "" {
		return nil, status.Error(codes.InvalidArgument, "order_id is required")
	}
	if req.Amount <= 0 {
		return nil, status.Error(codes.InvalidArgument, "amount must be greater than 0")
	}
	if req.Currency == "" {
		req.Currency = "MXN"
	}
	if req.PaymentMethod == "" {
		return nil, status.Error(codes.InvalidArgument, "payment_method is required")
	}
	if req.PaymentProvider == "" {
		return nil, status.Error(codes.InvalidArgument, "payment_provider is required")
	}

	// 🔥 Convertir map[string]string a map[string]interface{}
	paymentMethodDetails := make(map[string]interface{})
	for k, v := range req.PaymentMethodDetails {
		paymentMethodDetails[k] = v
	}

	createReq := &paymentdto.CreatePaymentRequest{
		OrderID:              req.OrderId,
		Amount:               req.Amount,
		Currency:             req.Currency,
		PaymentMethod:        req.PaymentMethod,
		PaymentProvider:      req.PaymentProvider,
		PaymentMethodDetails: paymentMethodDetails,
		SaveCard:             req.SaveCard,
	}

	resp, err := h.paymentService.CreatePayment(ctx, createReq)
	if errors.Is(err, services.ErrCheckoutOrganizerUnavailable) {
		return nil, status.Error(codes.FailedPrecondition, "organizer is unavailable for checkout")
	}
	if errors.Is(err, services.ErrCheckoutAcceptanceRequired) {
		return nil, status.Error(codes.FailedPrecondition, "checkout terms acceptance is required")
	}
	if err != nil {
		return nil, status.Error(codes.Internal, "payment creation failed")
	}

	// 🔥 Convertir ProviderInstructions a map[string]string
	providerInstructions := make(map[string]string)
	for k, v := range resp.ProviderInstructions {
		if str, ok := v.(string); ok {
			providerInstructions[k] = str
		}
	}

	// 🔥 Manejar ActionURL (posible nil)
	actionURL := ""
	if resp.ActionURL != nil {
		actionURL = *resp.ActionURL
	}

	// 🔥 Manejar ActionType (posible nil)
	actionType := ""
	if resp.ActionType != nil {
		actionType = *resp.ActionType
	}

	// 🔥 Manejar EstimatedCompletion (posible nil)
	var estimatedCompletion *timestamppb.Timestamp
	if resp.EstimatedCompletion != nil {
		estimatedCompletion = timestamppb.New(*resp.EstimatedCompletion)
	}

	return &osmi.PaymentProcessingResponse{
		PaymentId:            resp.PaymentID,
		Status:               resp.Status,
		RequiresAction:       resp.RequiresAction,
		ActionUrl:            actionURL,
		ActionType:           actionType,
		ProviderInstructions: providerInstructions,
		NextSteps:            resp.NextSteps,
		EstimatedCompletion:  estimatedCompletion,
	}, nil
}

// CreatePaymentIntent crea un PaymentIntent de Stripe CON reserva temporal de stock
func (h *PaymentHandler) CreatePaymentIntent(
	ctx context.Context,
	req *osmi.CreatePaymentIntentRequest,
) (*osmi.PaymentIntentResponse, error) {

	if req.OrderId == "" {
		return nil, status.Error(
			codes.InvalidArgument,
			"order_id is required",
		)
	}
	if h.buyerAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.buyerAccess.RequireOrderAccess(ctx, req.OrderId, req.GetCheckoutProof()); err != nil {
		return nil, privateAccessError(err)
	}

	if req.Currency == "" {
		req.Currency = "MXN"
	}

	createReq := &paymentdto.CreatePaymentIntentRequest{
		OrderID:  req.OrderId,
		Currency: req.Currency,
	}

	resp, err := h.paymentService.CreatePaymentIntent(
		ctx,
		createReq,
	)
	switch {
	case errors.Is(err, services.ErrCheckoutPilotClosed):
		return nil, status.Error(codes.Unavailable, "checkout temporarily unavailable")
	case errors.Is(err, services.ErrCheckoutPilotDenied):
		return nil, status.Error(codes.PermissionDenied, "checkout admission unavailable")
	case errors.Is(err, services.ErrCheckoutPilotScope):
		return nil, status.Error(codes.FailedPrecondition, "order is outside the authorized checkout scope")
	}
	if errors.Is(err, services.ErrCheckoutOrganizerUnavailable) {
		return nil, status.Error(codes.FailedPrecondition, "organizer is unavailable for checkout")
	}
	if errors.Is(err, services.ErrCheckoutAcceptanceRequired) {
		return nil, status.Error(codes.FailedPrecondition, "checkout terms acceptance is required")
	}
	if err != nil {
		return nil, status.Error(
			codes.Internal,
			"payment intent unavailable",
		)
	}

	return &osmi.PaymentIntentResponse{
		ClientSecret:    resp.ClientSecret,
		PaymentIntentId: resp.PaymentIntentID,
		Amount:          resp.Amount,
		Currency:        resp.Currency,
	}, nil
}

func (h *PaymentHandler) GetOrderConfirmation(
	ctx context.Context,
	req *osmi.GetOrderConfirmationRequest,
) (*osmi.OrderConfirmationResponse, error) {
	if req.OrderId == "" {
		return nil, status.Error(codes.InvalidArgument, "order_id is required")
	}
	if req.PaymentIntentId == "" {
		return nil, status.Error(codes.InvalidArgument, "payment_intent_id is required")
	}
	if h.buyerAccess == nil {
		return nil, status.Error(codes.Internal, "authorization unavailable")
	}
	if err := h.buyerAccess.RequireOrderAccess(ctx, req.OrderId, req.GetCheckoutProof()); err != nil {
		return nil, privateAccessError(err)
	}

	confirmation, err := h.paymentService.GetOrderConfirmation(
		ctx,
		req.OrderId,
		req.PaymentIntentId,
	)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, "order confirmation unavailable")
	}

	items := make([]*osmi.OrderConfirmationItem, 0, len(confirmation.Items))

	for _, item := range confirmation.Items {
		items = append(items, &osmi.OrderConfirmationItem{
			TicketTypeId:   item.TicketTypeID,
			TicketTypeName: item.TicketTypeName,
			Quantity:       int32(item.Quantity),
			UnitPrice:      item.UnitPrice,
			TotalPrice:     item.TotalPrice,
			EventName:      item.EventName,
		})
	}

	return &osmi.OrderConfirmationResponse{
		OrderId:       confirmation.OrderID,
		OrderStatus:   confirmation.OrderStatus,
		PaymentStatus: confirmation.PaymentStatus,
		CustomerEmail: confirmation.CustomerEmail,
		CustomerName:  confirmation.CustomerName,
		TotalAmount:   confirmation.TotalAmount,
		Currency:      confirmation.Currency,
		Items:         items,
	}, nil
}
