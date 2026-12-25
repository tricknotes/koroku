package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestLinks(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	blog, shop, auth := mustCreateApp(t, s, "blog"), mustCreateApp(t, s, "shop"), mustCreateApp(t, s, "auth")

	link, err := s.CreateLink(ctx, Link{AppID: blog.ID, Name: "sso", TargetID: auth.ID, Services: []string{"web", "worker"}}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if link.AppSlug != "blog" || link.TargetSlug != "auth" || !slices.Equal(link.Services, []string{"web", "worker"}) || !link.CreatedAt.Equal(testNow) {
		t.Errorf("created link = %+v", link)
	}
	if _, err := s.CreateLink(ctx, Link{AppID: blog.ID, Name: "sso", TargetID: shop.ID, Services: []string{"web"}}, testNow); !errors.Is(err, ErrLinkNameTaken) {
		t.Errorf("the name again: %v", err)
	}
	// Another app may use the same name.
	if _, err := s.CreateLink(ctx, Link{AppID: shop.ID, Name: "sso", TargetID: auth.ID, Services: []string{"web"}}, testNow); err != nil {
		t.Errorf("the name in another app: %v", err)
	}
	if _, err := s.CreateLink(ctx, Link{AppID: shop.ID, Name: "me", TargetID: shop.ID, Services: []string{"web"}}, testNow); err == nil {
		t.Error("an app was linked to itself")
	}
	if _, err := s.CreateLink(ctx, Link{AppID: shop.ID, Name: "gone", TargetID: 999, Services: []string{"web"}}, testNow); !errors.Is(err, ErrNotFound) {
		t.Errorf("link to a missing app: %v", err)
	}

	blog.IdleSleep = true
	if err := s.UpdateApp(ctx, blog, testNow); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateLink(ctx, Link{AppID: shop.ID, Name: "blog", TargetID: blog.ID, Services: []string{"web"}}, testNow); !errors.Is(err, ErrLinkTargetSleeps) {
		t.Errorf("link to an app that sleeps: %v", err)
	}

	names := func(links []Link, err error) []string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range links {
			out = append(out, l.AppSlug+">"+l.TargetSlug)
		}
		return out
	}
	if got := names(s.ListLinksOf(ctx, auth.ID)); !slices.Equal(got, []string{"blog>auth", "shop>auth"}) {
		t.Errorf("links of auth = %v", got)
	}
	if got := names(s.ListLinksOf(ctx, blog.ID)); !slices.Equal(got, []string{"blog>auth"}) {
		t.Errorf("links of blog = %v", got)
	}

	// Only the calling app's own links are found and deleted.
	if _, err := s.GetLink(ctx, auth.ID, link.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("get through the target: %v", err)
	}
	if err := s.DeleteLink(ctx, shop.ID, link.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete through another app: %v", err)
	}
	if err := s.DeleteLink(ctx, blog.ID, link.ID); err != nil {
		t.Error(err)
	}
	// Deleting either end takes the link with it.
	if err := s.DeleteApp(ctx, auth.ID); err != nil {
		t.Fatal(err)
	}
	if got := names(s.ListLinks(ctx)); len(got) != 0 {
		t.Errorf("links after deleting the target = %v", got)
	}
}
