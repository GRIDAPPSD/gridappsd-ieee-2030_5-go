package sep2embed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/GRIDAPPSD/ieee-2030_5-server-go/pkg/sep2adminplane"
)

// The bridge writes DERControls straight to the store, with no lifecycle
// record, so the admin list can report their cancelled and superseded status
// only from the status stored on the control.
func TestAdminControlListReportsBridgeCancelledAndSuperseded(t *testing.T) {
	t.Parallel()

	const t0 = controlClockUnix
	e, reg, clock, scope := newSendEmbed(t, t0)

	// The later, shorter send supersedes the first control and cancels the
	// first send's follow-on, which would start after the later pair ends.
	first, err := e.ApplyControlFor(context.Background(), reg, targetWDelta("mrid-a", 0, -2000), 3600)
	if err != nil {
		t.Fatalf("first send: %v", err)
	}
	clock.set(t0 + 100)
	if _, err := e.ApplyControlFor(context.Background(), reg, targetWDelta("mrid-a", 0, 1500), 60); err != nil {
		t.Fatalf("later send: %v", err)
	}

	controls := storedControls(t, e, scope)
	superseded := controlByID(t, controls, first.ControlID)
	cancelled := controlByID(t, controls, first.FollowOnID)

	const key = "embed-admin-key-0123"
	plane, err := sep2adminplane.New(sep2adminplane.Config{
		Stores:       e.Stores(),
		Notifier:     e.Notifier(),
		AdminKey:     key,
		AllowedHosts: []string{"localhost"},
		ReadOnly:     true,
	})
	if err != nil {
		t.Fatalf("sep2adminplane.New: %v", err)
	}
	q := url.Values{"device": {urlIndexFor(t, e.Stores(), "mrid-a")}}
	req := httptest.NewRequest(http.MethodGet, "/api/der/controls?"+q.Encode(), nil)
	req.RemoteAddr = "127.0.0.1:40000"
	req.Host = "localhost"
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	plane.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/der/controls: %d %s", rec.Code, rec.Body.String())
	}

	var list struct {
		Controls []struct {
			MRID        string `json:"mRID"`
			EventStatus struct {
				CurrentStatus uint8  `json:"currentStatus"`
				Status        string `json:"status"`
			} `json:"eventStatus"`
		} `json:"controls"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Controls) != len(controls) {
		t.Fatalf("listed %d controls, stored %d", len(list.Controls), len(controls))
	}

	for _, tc := range []struct {
		name       string
		mrid       string
		wantStatus uint8
		wantWord   string
	}{
		{"superseded", superseded.MRID, superseded.EventStatus.CurrentStatus, "superseded"},
		{"cancelled", cancelled.MRID, cancelled.EventStatus.CurrentStatus, "cancelled"},
	} {
		found := false
		for _, c := range list.Controls {
			if c.MRID != tc.mrid {
				continue
			}
			found = true
			if c.EventStatus.CurrentStatus != tc.wantStatus || c.EventStatus.Status != tc.wantWord {
				t.Errorf("%s control listed as currentStatus=%d status=%q, want %d %q",
					tc.name, c.EventStatus.CurrentStatus, c.EventStatus.Status, tc.wantStatus, tc.wantWord)
			}
		}
		if !found {
			t.Errorf("%s control %s is not in the listing", tc.name, tc.mrid)
		}
	}
	if superseded.EventStatus.CurrentStatus != 4 || cancelled.EventStatus.CurrentStatus != 2 {
		t.Errorf("stored statuses = %d and %d, want 4 (superseded) and 2 (cancelled)",
			superseded.EventStatus.CurrentStatus, cancelled.EventStatus.CurrentStatus)
	}
}
