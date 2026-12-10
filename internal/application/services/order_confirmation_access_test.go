package services

import (
	"context"
	"errors"
	"testing"

	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

type confirmationPaymentRepository struct{ repository.PaymentRepository }

func (*confirmationPaymentRepository) FindByTransactionID(_ context.Context, id string) (*entities.Payment, error) {
	if id != "pi_own" {
		return nil, errors.New("not found")
	}
	return &entities.Payment{OrderID: 1}, nil
}

type confirmationOrderRepository struct {
	repository.OrderRepository
	itemsRead bool
}

func (*confirmationOrderRepository) FindByPublicID(_ context.Context, id string) (*entities.Order, error) {
	if id == "order_own" {
		return &entities.Order{ID: 1, PublicID: id, Status: "completed", PaymentStatus: "paid"}, nil
	}
	return &entities.Order{ID: 2, PublicID: id, Status: "completed", PaymentStatus: "paid"}, nil
}

func (r *confirmationOrderRepository) GetItems(context.Context, int64) ([]*entities.OrderItem, error) {
	r.itemsRead = true
	return nil, nil
}

func TestOrderConfirmationRejectsChangedOrderOrPaymentIdentifier(t *testing.T) {
	orders := &confirmationOrderRepository{}
	s := NewPaymentService(&confirmationPaymentRepository{}, orders, nil, nil, nil, nil, "", nil)
	for _, pair := range [][2]string{{"order_other", "pi_own"}, {"order_own", "pi_other"}, {"", "pi_own"}, {"order_own", ""}} {
		confirmation, err := s.GetOrderConfirmation(context.Background(), pair[0], pair[1])
		if err == nil || confirmation != nil {
			t.Fatalf("confirmation disclosed another order for %q / %q", pair[0], pair[1])
		}
	}
	if orders.itemsRead {
		t.Fatal("unauthorized confirmation loaded order items")
	}
}
