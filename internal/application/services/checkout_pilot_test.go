package services

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCheckoutPilotFailsClosedOnInvalidPolicy(t *testing.T) {
	before := time.Now()
	pilot, err := LoadCheckoutPilot("", "")
	if err != nil || pilot.available(before) != nil {
		t.Fatal("legacy checkout must stay available when the pilot is not configured")
	}

	file := filepath.Join(t.TempDir(), "pilot.json")
	if err := os.WriteFile(file, []byte("{\"unexpected\":true}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ mode, path string }{
		{"active", ""},
		{"active", file},
		{"active", file + ".missing"},
		{"", file},
		{"different", ""},
	} {
		pilot, err = LoadCheckoutPilot(test.mode, test.path)
		if err == nil || !errors.Is(pilot.available(before), ErrCheckoutPilotClosed) {
			t.Errorf("invalid configuration did not close checkout: %q", test.mode)
		}
	}

	pilot, err = LoadCheckoutPilot("closed", "")
	if err != nil || !errors.Is(pilot.available(before), ErrCheckoutPilotClosed) {
		t.Fatal("the explicit rollback mode must close checkout")
	}
}

func TestCheckoutPilotWindowBoundaries(t *testing.T) {
	start := time.Now().UTC()
	end := start.Add(time.Minute)
	pilot := &CheckoutPilot{policy: &checkoutPilotConfig{StartsAt: start, EndsAt: end}}
	for _, test := range []struct {
		time time.Time
		open bool
	}{
		{start.Add(-time.Nanosecond), false},
		{start, true},
		{end.Add(-time.Nanosecond), true},
		{end, false},
	} {
		if (pilot.available(test.time) == nil) != test.open {
			t.Errorf("unexpected checkout availability at %v", test.time)
		}
	}
}
