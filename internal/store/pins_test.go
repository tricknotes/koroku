package store

import (
	"context"
	"testing"
)

func TestAppPins(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	blog := mustCreateApp(t, s, "blog")
	shop := mustCreateApp(t, s, "shop")

	for _, step := range []struct {
		user, app int64
		pinned    bool
	}{
		{1, blog.ID, true},
		{1, blog.ID, true}, // pinning twice is fine
		{1, shop.ID, true},
		{1, shop.ID, false},
		{1, shop.ID, false}, // so is unpinning twice
		{7, shop.ID, true},
	} {
		if err := s.SetAppPin(ctx, step.user, step.app, step.pinned, testNow); err != nil {
			t.Fatalf("SetAppPin(%+v): %v", step, err)
		}
	}
	if pins, err := s.PinnedApps(ctx, 1); err != nil || len(pins) != 1 || !pins[blog.ID] {
		t.Errorf("pins of user 1 = %v, %v", pins, err)
	}
	if pins, _ := s.PinnedApps(ctx, 7); len(pins) != 1 || !pins[shop.ID] {
		t.Errorf("pins of user 7 = %v", pins)
	}

	// Deleting an app takes its pins with it.
	if err := s.DeleteApp(ctx, blog.ID); err != nil {
		t.Fatal(err)
	}
	if pins, _ := s.PinnedApps(ctx, 1); len(pins) != 0 {
		t.Errorf("pins after deleting blog = %v", pins)
	}

	// Removing a member takes theirs.
	if err := s.AddMember(ctx, Member{GitHubUserID: 7, Login: "mia", AddedAt: testNow}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteMember(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if pins, _ := s.PinnedApps(ctx, 7); len(pins) != 0 {
		t.Errorf("pins after removing the member = %v", pins)
	}
}
