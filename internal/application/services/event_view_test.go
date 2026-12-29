package services

import (
	"context"
	"errors"
	"testing"

	"github.com/osmitickets-stack/osmi-server/internal/domain/entities"
	"github.com/osmitickets-stack/osmi-server/internal/domain/repository"
)

type viewOnlyEventRepo struct {
	repository.EventRepository
	event         *entities.Event
	viewCount     int
	updateCalled  bool
	counterCalled bool
}

func (r *viewOnlyEventRepo) GetByPublicID(context.Context, string) (*entities.Event, error) {
	return r.event, nil
}

func (r *viewOnlyEventRepo) Update(context.Context, *entities.Event) error {
	r.updateCalled = true
	return errors.New("event read attempted a business-field update")
}

func (r *viewOnlyEventRepo) IncrementViewCount(_ context.Context, id int64) (int, error) {
	if id != r.event.ID {
		return 0, errors.New("wrong event counter target")
	}
	r.counterCalled = true
	return r.viewCount, nil
}

func TestGetEventRecordsViewWithoutRewritingEvent(t *testing.T) {
	repo := &viewOnlyEventRepo{event: &entities.Event{ID: 42, PublicID: "synthetic", ViewCount: 3}, viewCount: 4}
	event, err := NewEventService(repo, nil, nil, nil, nil).GetEvent(context.Background(), "synthetic")
	if err != nil || event.ViewCount != 4 || !repo.counterCalled || repo.updateCalled {
		t.Fatalf("unsafe event read: err=%v count=%d counter=%t update=%t", err, event.ViewCount, repo.counterCalled, repo.updateCalled)
	}
}
