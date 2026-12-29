package grpc

import (
	"context"
	"errors"
	"strings"
	"testing"

	osmi "github.com/osmitickets-stack/osmi-protobuf/gen/pb"
	"github.com/osmitickets-stack/osmi-server/internal/application/services"
	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type privateErrorEventRepo struct{ repository.EventRepository }

func (privateErrorEventRepo) GetByPublicID(context.Context, string) (*entities.Event, error) {
	return nil, errors.New("private-db-host.example.invalid: synthetic repository failure")
}

type allowingEventAccess struct{ deniedEventAccess }

func (allowingEventAccess) RequireEventManager(context.Context, string) error         { return nil }
func (allowingEventAccess) RequirePublicEventOrManager(context.Context, string) error { return nil }

func TestCategoryRepositoryFailureDoesNotReachAPIResponse(t *testing.T) {
	h := NewCategoryHandler(services.NewCategoryService(nil, privateErrorEventRepo{}))
	h.SetEventAuthorization(allowingEventAccess{})

	_, err := h.CreateCategory(context.Background(), &osmi.CreateCategoryRequest{
		EventId: "synthetic-event", Name: "Synthetic category",
	})
	if status.Code(err) != codes.Internal || strings.Contains(err.Error(), "private-db-host") {
		t.Fatalf("create category exposed repository detail or wrong status: %v", err)
	}

	_, err = h.GetEventCategories(context.Background(), &osmi.GetEventCategoriesRequest{
		PublicId: "synthetic-event",
	})
	if status.Code(err) != codes.NotFound || strings.Contains(err.Error(), "private-db-host") {
		t.Fatalf("list categories exposed repository detail or wrong status: %v", err)
	}
}
