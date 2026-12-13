package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// listPins returns which apps GET /api/apps reports as pinned for b.
func listPins(t *testing.T, b *browser) map[string]bool {
	t.Helper()
	rec := b.do(http.MethodGet, "/api/apps", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list apps: %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Apps []appJSON `json:"apps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	pins := map[string]bool{}
	for _, a := range out.Apps {
		pins[a.Slug] = a.Pinned
	}
	return pins
}

// Pins belong to the user who set them: a viewer may pin, and neither the
// owner's nor another member's list changes (ARCHITECTURE 9.1).
func TestPinsArePerUser(t *testing.T) {
	f := newRoleFixture(t)
	viewer := f.as[viewerID]

	rec := viewer.do(http.MethodPut, "/api/apps/blog/pin", "", originHeader)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"pinned\":true}\n" {
		t.Fatalf("pin as a viewer: %d %s", rec.Code, rec.Body)
	}
	if rec := viewer.do(http.MethodPut, "/api/apps/blog/pin", "", originHeader); rec.Code != http.StatusOK {
		t.Errorf("pin again: %d %s", rec.Code, rec.Body)
	}
	if pins := listPins(t, viewer); !pins["blog"] {
		t.Errorf("viewer's pins = %v", pins)
	}
	if pins := listPins(t, f.owner); pins["blog"] || pins["shop"] {
		t.Errorf("owner's pins = %v", pins)
	}
	if pins := listPins(t, f.as[managerID]); pins["blog"] {
		t.Errorf("manager's pins = %v", pins)
	}

	rec = f.owner.do(http.MethodPut, "/api/apps/shop/pin", "", originHeader)
	if rec.Code != http.StatusOK {
		t.Fatalf("pin as the owner: %d %s", rec.Code, rec.Body)
	}
	rec = f.owner.do(http.MethodGet, "/api/apps/shop", "", nil)
	var app appJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &app); err != nil || !app.Pinned {
		t.Errorf("GET shop as the owner: pinned = %v, %v", app.Pinned, err)
	}

	rec = viewer.do(http.MethodDelete, "/api/apps/blog/pin", "", originHeader)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"pinned\":false}\n" {
		t.Fatalf("unpin: %d %s", rec.Code, rec.Body)
	}
	if pins := listPins(t, viewer); pins["blog"] {
		t.Errorf("viewer's pins after unpinning = %v", pins)
	}

	// A pin changes nothing a cross-site page could use, but it is still a
	// change and needs the console's Origin.
	if rec := viewer.do(http.MethodPut, "/api/apps/blog/pin", "", nil); rec.Code != http.StatusForbidden {
		t.Errorf("pin without Origin: %d %s", rec.Code, rec.Body)
	}
}

// Review apps have no row in the list, so they cannot be pinned.
func TestPinRefusesReviewApps(t *testing.T) {
	f := newReviewFixture(t)
	if rec := f.owner.do(http.MethodPost, "/api/apps/blog/review-apps", `{"pr_number":12}`, originHeader); rec.Code != http.StatusCreated {
		t.Fatalf("create review app: %d %s", rec.Code, rec.Body)
	}
	rec := f.owner.do(http.MethodPut, "/api/apps/blog-pr-12/pin", "", originHeader)
	if rec.Code != http.StatusUnprocessableEntity || errorCode(t, rec) != "validation_failed" {
		t.Errorf("pin a review app: %d %s", rec.Code, rec.Body)
	}
}
