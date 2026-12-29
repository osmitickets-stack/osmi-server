package grpc

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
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
	if status.Code(err) != codes.Internal || strings.Contains(err.Error(), "private-db-host") {
		t.Fatalf("list categories exposed repository detail or wrong status: %v", err)
	}
}

type publicReadEventRepo struct {
	repository.EventRepository
	event *entities.Event
	err   error
}

func (r publicReadEventRepo) GetByPublicID(context.Context, string) (*entities.Event, error) {
	return r.event, r.err
}

func TestPublicEventReadsPreservePrivacyAndClassifyFailures(t *testing.T) {
	for _, tc := range []struct {
		name    string
		repo    publicReadEventRepo
		code    codes.Code
		message string
	}{
		{"missing", publicReadEventRepo{err: repository.ErrEventNotFound}, codes.NotFound, "event not found"},
		{"private", publicReadEventRepo{event: &entities.Event{Visibility: "private", Status: "published"}}, codes.NotFound, "event not found"},
		{"draft", publicReadEventRepo{event: &entities.Event{Visibility: "public", Status: "draft"}}, codes.NotFound, "event not found"},
		{"repository failure", publicReadEventRepo{err: errors.New("private-db-host: synthetic failure")}, codes.Internal, "event data unavailable"},
		{"deadline", publicReadEventRepo{err: context.DeadlineExceeded}, codes.DeadlineExceeded, "event temporarily unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			auth := services.NewBuyerAuthorizationService(nil, nil)
			auth.SetEventManagementRepos(tc.repo, nil)
			events := NewEventHandler(nil)
			events.SetEventAuthorization(auth)
			categories := NewCategoryHandler(nil)
			categories.SetEventAuthorization(auth)
			tickets := NewTicketTypeHandler(nil)
			tickets.SetEventAuthorization(auth)
			_, eventErr := events.GetEvent(ctx, &osmi.GetEventRequest{PublicId: "synthetic-event"})
			_, categoryErr := categories.GetEventCategories(ctx, &osmi.GetEventCategoriesRequest{PublicId: "synthetic-event"})
			_, ticketErr := tickets.ListTicketTypes(ctx, &osmi.ListTicketTypesRequest{EventId: "synthetic-event"})
			for _, err := range []error{eventErr, categoryErr, ticketErr} {
				if status.Code(err) != tc.code || status.Convert(err).Message() != tc.message {
					t.Fatalf("unexpected public response: %v", err)
				}
			}
		})
	}
}

type emptyPublicTicketRepo struct {
	repository.TicketTypeRepository
}

func (emptyPublicTicketRepo) FindByEventPublicID(context.Context, string) ([]*entities.TicketType, error) {
	return nil, nil
}

type publicSaleEventRepo struct {
	repository.EventRepository
	reads   int
	saleErr error
}

func (r *publicSaleEventRepo) GetByPublicID(context.Context, string) (*entities.Event, error) {
	r.reads++
	if r.reads == 2 && r.saleErr != nil {
		return nil, r.saleErr
	}
	return &entities.Event{Visibility: "public", Status: "published"}, nil
}

type publicOnlyEventAccess struct{ deniedEventAccess }

func (publicOnlyEventAccess) RequirePublicEventOrManager(context.Context, string) error { return nil }

func TestPublicTicketAvailabilityDoesNotReportFailureAsEmpty(t *testing.T) {
	for _, failure := range []error{nil, errors.New("private-db-host: synthetic failure")} {
		eventRepo := &publicSaleEventRepo{saleErr: failure}
		h := NewTicketTypeHandler(services.NewTicketTypeService(emptyPublicTicketRepo{}, eventRepo))
		h.SetEventAuthorization(publicOnlyEventAccess{})
		result, err := h.ListTicketTypes(context.Background(), &osmi.ListTicketTypesRequest{EventId: "synthetic-event"})
		if failure == nil {
			if err != nil || result == nil || result.TotalCount != 0 || len(result.TicketTypes) != 0 {
				t.Fatalf("empty availability must succeed: %v %v", result, err)
			}
		} else if result != nil || status.Code(err) != codes.Internal ||
			status.Convert(err).Message() != "event data unavailable" {
			t.Fatalf("availability lookup failure was not classified safely: %v %v", result, err)
		}
	}
}

type publicEventHTTPServer struct {
	osmi.UnimplementedOsmiServiceServer
	handler *EventHandler
}

func (s publicEventHTTPServer) GetEvent(ctx context.Context, req *osmi.GetEventRequest) (*osmi.EventResponse, error) {
	return s.handler.GetEvent(ctx, req)
}

func TestPublicEventHTTPKeepsNotFoundAndUnavailableSeparate(t *testing.T) {
	for _, tc := range []struct {
		name string
		repo publicReadEventRepo
		want int
	}{
		{"missing", publicReadEventRepo{err: repository.ErrEventNotFound}, http.StatusNotFound},
		{"private", publicReadEventRepo{event: &entities.Event{Visibility: "private", Status: "published"}}, http.StatusNotFound},
		{"repository failure", publicReadEventRepo{err: errors.New("private-db-host: synthetic failure")}, http.StatusInternalServerError},
		{"deadline", publicReadEventRepo{err: context.DeadlineExceeded}, http.StatusGatewayTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auth := services.NewBuyerAuthorizationService(nil, nil)
			auth.SetEventManagementRepos(tc.repo, nil)
			handler := NewEventHandler(nil)
			handler.SetEventAuthorization(auth)
			// Gateway's generated HTTP route uses the grpc-gateway default error handler.
			mux := runtime.NewServeMux()
			if err := osmi.RegisterOsmiServiceHandlerServer(context.Background(), mux, publicEventHTTPServer{handler: handler}); err != nil {
				t.Fatal(err)
			}
			out := httptest.NewRecorder()
			mux.ServeHTTP(out, httptest.NewRequest(http.MethodGet, "/v1/events/9e67ce81-8f99-4c35-9b58-cba218cbc040", nil))
			if out.Code != tc.want || strings.Contains(out.Body.String(), "private-db-host") {
				t.Fatalf("unexpected response: %d %s", out.Code, out.Body.String())
			}
		})
	}
}
