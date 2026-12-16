package adminui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"math"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GRIDAPPSD/ieee-2030_5-core-go/pkg/sep2"

	"github.com/GRIDAPPSD/gridappsd-ieee-2030_5-go/internal/sep2embed"
	"github.com/GRIDAPPSD/gridappsd-ieee-2030_5-go/internal/telemetryhistory"
)

// Watts control routes. They sit outside the Bearer gate by decision: anyone
// who reaches the admin port can send a real DERControl to any registered
// device. The Host allowlist still applies, and a send must be JSON, which a
// cross-site form cannot produce without a preflight this server never
// answers.
const (
	controlSendPattern   = "POST /apps/soc/api/control"
	controlStatusPattern = "GET /apps/soc/api/control/{id}"
	// controlActivePattern is a literal path under the status pattern's {id}
	// wildcard; the mux serves the more specific pattern, and a send id is
	// 16 hex digits, so it can never be "active".
	controlActivePattern = "/apps/soc/api/control/active"

	// maxControlBody bounds a send request; a real one is under 100 bytes.
	maxControlBody = 1 << 10

	// controlBurst and controlRefillEvery bound how fast the unauthenticated
	// route can issue controls: a burst of controlBurst, then one request per
	// controlRefillEvery, for all callers together.
	controlBurst       = 10
	controlRefillEvery = time.Second

	controlRateLimited = "too many control requests; wait a moment and retry"

	// The duration range a send offers. A stop is a 0 W control held for the
	// default duration; the device then follows the 0 W follow-on anyway.
	minControlSeconds     = 60
	maxControlSeconds     = 3600
	defaultControlSeconds = 300

	// notMovingSeconds is how long after the first judged report the device
	// may sit still before the verdict says so; the control's own duration
	// caps it.
	notMovingSeconds = 180

	// controlPickupSeconds is how long after the start a device that posts no
	// Received response is assumed to take to pick the control up: one poll
	// of the fleet's 30 s poll rate. Reports before then still show the old
	// command.
	controlPickupSeconds = 30

	// maxControlRecords bounds the in-memory ledger of sends the status route
	// answers from; the oldest is dropped first. A fleet-wide send adds one
	// record per device, so 2048 keeps several sends of the 58-device fleet
	// (about 35) where 256 held fewer than five.
	maxControlRecords = 2048

	// controlAllTimeout bounds an all-devices send that no longer follows its
	// request's cancellation, so a stuck store cannot hold it forever.
	controlAllTimeout = 2 * time.Minute

	// maxStatusReports bounds the SoC reports one status body carries.
	maxStatusReports = 200

	controlCleanupWarning = "an older scheduled control was not cancelled"
	controlNoStopWarning  = "the control is in service, but the 0 W stop after it was not scheduled; it holds until its end and nothing stops it then"
)

// eventStatusCancelledRandomized is EventStatus.currentStatus 3, Cancelled
// with Randomization; core names no constant for it.
const eventStatusCancelledRandomized uint8 = 3

// Verdicts of a send, judged by the reported state of charge.
const (
	verdictWaiting   = "waiting"
	verdictMoving    = "moving"
	verdictReached   = "reached"
	verdictNotMoving = "not_moving"
	verdictWrongWay  = "wrong_way"
	// verdictStopped marks a 0 W send, which has no direction to judge.
	verdictStopped = "stopped"
)

// tokenBucket is a mutex-guarded token bucket on an injected clock.
type tokenBucket struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
	burst  float64
	every  time.Duration
}

func newTokenBucket(now time.Time) *tokenBucket {
	return newBucket(now, controlBurst, controlRefillEvery)
}

// newBucket starts a full bucket of burst tokens that refills one token per
// every.
func newBucket(now time.Time, burst int, every time.Duration) *tokenBucket {
	return &tokenBucket{tokens: float64(burst), last: now, burst: float64(burst), every: every}
}

// allow takes one token if there is one.
func (b *tokenBucket) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if el := now.Sub(b.last); el > 0 {
		b.tokens = min(b.burst, b.tokens+float64(el)/float64(b.every))
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// ControlSource is what the watts routes need from the embedded server.
type ControlSource interface {
	ApplyControlFor(ctx context.Context, delta sep2embed.ControlDelta, durationSeconds uint32) (sep2embed.ControlSend, error)
	ControlSnapshot(ctx context.Context, deviceMRID, controlID string) (sep2embed.DERControlSnapshot, bool, error)
	ResponsesFor(ctx context.Context, subject string, since int64) ([]sep2embed.ResponseSnapshot, error)
	// ControlsFor returns every control still served for a device.
	ControlsFor(ctx context.Context, deviceMRID string) ([]sep2embed.DERControlSnapshot, error)
	// BusIssued reports whether the bus path issued the control with the
	// given store id, as far as its bounded in-memory record knows.
	BusIssued(controlID string) bool
	// DirectionPink reports whether the device's last direction change was
	// charge to discharge.
	DirectionPink(deviceMRID string) bool
	// EndedControl returns the record kept for a control after it left the
	// store, so a stop that no status read saw is still dated.
	EndedControl(mrid string) (sep2embed.EndedControl, bool)
}

// controlRequest is the POST body. Watts and DurationSeconds are pointers so
// a missing value is told apart from 0.
type controlRequest struct {
	MRID            string `json:"mrid"`
	Watts           *int64 `json:"watts"`
	DurationSeconds *int64 `json:"durationSeconds"`
	Stop            bool   `json:"stop"`
}

type errorResponse struct {
	Error string `json:"error"`
}

// controlRecord is what the bridge remembers of one send.
type controlRecord struct {
	id, mrid    string
	watts       int64
	seconds     uint32
	start, end  int64
	controlID   string
	followOnID  string
	controlMRID string
	// stoppedAt is when the served control stopped being in force before its
	// end (superseded or cancelled), 0 while none has been seen.
	stoppedAt int64
	// warning is shown with every status of the send.
	warning string
}

// controlLedger holds the last maxControlRecords sends.
type controlLedger struct {
	mu    sync.Mutex
	byID  map[string]*controlRecord
	order []string
}

func newControlLedger() *controlLedger {
	return &controlLedger{byID: map[string]*controlRecord{}}
}

func (l *controlLedger) add(r *controlRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.byID[r.id] = r
	l.order = append(l.order, r.id)
	for len(l.order) > maxControlRecords {
		delete(l.byID, l.order[0])
		l.order = l.order[1:]
	}
}

// get returns a copy so the caller reads it without the lock.
func (l *controlLedger) get(id string) (controlRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.byID[id]
	if !ok {
		return controlRecord{}, false
	}
	return *r, true
}

// pageControlIDs returns the store ids of every control the page issued
// since the bridge started, follow-ons included, within the ledger's bound.
func (l *controlLedger) pageControlIDs() map[string]struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	ids := make(map[string]struct{}, 2*len(l.byID))
	for _, r := range l.byID {
		ids[r.controlID] = struct{}{}
		if r.followOnID != "" {
			ids[r.followOnID] = struct{}{}
		}
	}
	return ids
}

// learnMRID remembers the control's mRID the first time it is seen, because
// the control leaves the store after it ends and its responses are keyed by
// the mRID.
func (l *controlLedger) learnMRID(id, mrid string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r, ok := l.byID[id]; ok && r.controlMRID == "" {
		r.controlMRID = mrid
	}
}

// learnStoppedAt remembers the first time a control was seen no longer in
// force, because the control leaves the store after it ends and nothing
// then says when it stopped. It returns the time kept.
func (l *controlLedger) learnStoppedAt(id string, at int64) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.byID[id]
	if !ok {
		return at
	}
	if r.stoppedAt == 0 {
		r.stoppedAt = at
	}
	return r.stoppedAt
}

func newControlID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func (s *Server) mountControl(mux *http.ServeMux) {
	mux.Handle(controlSendPattern, socHeaders(s.hostAllowlist(withRemote(http.HandlerFunc(s.handleControlSend)))))
	mux.Handle(controlAllPattern, socHeaders(s.hostAllowlist(withRemote(http.HandlerFunc(s.handleControlAll)))))
	mux.Handle("GET "+controlActivePattern, s.socGetGate(http.HandlerFunc(s.handleControlActive)))
	mux.Handle(controlStatusPattern, socHeaders(s.hostAllowlist(http.HandlerFunc(s.handleControlStatus))))
}

// decodeControlJSON runs the checks every control send shares, after the
// rate limit: the JSON content type, the body bound, no unknown field and a
// single object. It answers the refusal itself and reports false.
func decodeControlJSON[T any](w http.ResponseWriter, r *http.Request, shape string) (T, bool) {
	var req T
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, errorResponse{"content type must be application/json"})
		return req, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxControlBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeJSON(w, http.StatusRequestEntityTooLarge, errorResponse{"request body too large"})
			return req, false
		}
		writeJSON(w, http.StatusBadRequest, errorResponse{shape})
		return req, false
	}
	if dec.More() {
		writeJSON(w, http.StatusBadRequest, errorResponse{"body must hold one JSON object"})
		return req, false
	}
	return req, true
}

func (s *Server) handleControlSend(w http.ResponseWriter, r *http.Request) {
	if !s.controlLimit.allow(s.now()) {
		w.Header().Set("Retry-After", "1")
		writeJSON(w, http.StatusTooManyRequests, errorResponse{controlRateLimited})
		return
	}
	req, ok := decodeControlJSON[controlRequest](w, r, "body must be a JSON object with mrid and watts, or mrid and stop")
	if !ok {
		return
	}

	watts, seconds, msg := req.resolve()
	if msg != "" {
		writeJSON(w, http.StatusBadRequest, errorResponse{msg})
		return
	}

	rec, warning, err := s.issueControl(r.Context(), req.MRID, watts, seconds)
	if err != nil {
		if errors.Is(err, errNoStatusID) {
			writeJSON(w, http.StatusInternalServerError, errorResponse{"control issued but no status id could be made"})
			return
		}
		code, msg := controlFailure(err)
		if code == http.StatusInternalServerError {
			log.Printf("adminui: watts control for %s refused: %v", logEsc(req.MRID), logEsc(err))
		}
		if code == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "1")
		}
		writeJSON(w, code, errorResponse{msg})
		return
	}
	id, send := rec.id, sep2embed.ControlSend{Start: rec.start, End: rec.end}

	// The route takes no credential, so this line is the only record of who
	// sent the control.
	log.Printf("adminui: watts control accepted from %s: device=%s watts=%s duration=%ss id=%s",
		logEsc(remoteFrom(r.Context())), logEsc(req.MRID), logEsc(watts), logEsc(seconds), logEsc(id))

	st, serr := s.controlStatus(r.Context(), *rec, nil)
	if serr != nil {
		log.Printf("adminui: watts control %s status: %v", logEsc(id), logEsc(serr))
		st = controlStatusResponse{ID: id, MRID: req.MRID, Watts: watts, DurationSeconds: seconds,
			StartedAt: send.Start, EndsAt: send.End, Now: s.now().Unix(), Stop: watts == 0, ControlState: "unknown",
			ResponseStatuses: []int{}, Reports: []outputPointResponse{}, Verdict: verdictWaiting, Warning: warning}
	}
	writeJSON(w, http.StatusOK, st)
}

// errNoStatusID marks a control that was issued but got no status id.
var errNoStatusID = errors.New("adminui: no status id could be made")

// issueControl sends one watts control through the embed, as the single and
// the all-devices routes both do, and records it in the ledger. A non-nil
// error means the control was not recorded: errNoStatusID when it was issued
// without a status id, otherwise the embed's refusal.
func (s *Server) issueControl(ctx context.Context, mrid string, watts int64, seconds uint32) (*controlRecord, string, error) {
	delta := sep2embed.ControlDelta{
		Object:    mrid,
		Attribute: "DERControl.DERControlBase.opModTargetW",
		Value:     map[string]any{"multiplier": 0.0, "value": float64(watts)},
	}
	send, err := s.control.ApplyControlFor(ctx, delta, seconds)
	warning := ""
	switch {
	case err == nil:
	case send.ControlID == "":
		return nil, "", err
	case errors.Is(err, sep2embed.ErrControlFollowOnNotWritten):
		log.Printf("adminui: watts control for %s issued without its 0 W follow-on: %v", logEsc(mrid), logEsc(err))
		warning = controlNoStopWarning
	default:
		// Both controls are in service; only the cancel of an older
		// scheduled control failed.
		log.Printf("adminui: watts control for %s issued with a cleanup failure: %v", logEsc(mrid), logEsc(err))
		warning = controlCleanupWarning
	}

	id, err := newControlID()
	if err != nil {
		log.Printf("adminui: watts control id: %v", logEsc(err))
		return nil, warning, errNoStatusID
	}
	rec := &controlRecord{
		id: id, mrid: mrid, watts: watts, seconds: seconds,
		start: send.Start, end: send.End, controlID: send.ControlID, followOnID: send.FollowOnID, warning: warning,
	}
	// A failure here only delays learning the mRID to the first status read.
	if snap, ok, err := s.control.ControlSnapshot(ctx, mrid, send.ControlID); err != nil {
		log.Printf("adminui: watts control for %s: control snapshot: %v", logEsc(mrid), logEsc(err))
	} else if ok {
		rec.controlMRID = snap.MRID
	}
	s.controls.add(rec)
	return rec, warning, nil
}

// resolve checks the request's shape and returns the watts and the duration
// in seconds to issue, or a message for a 400.
func (c controlRequest) resolve() (watts int64, seconds uint32, msg string) {
	if c.MRID == "" {
		return 0, 0, "mrid is required"
	}
	if c.Stop {
		if c.Watts != nil || c.DurationSeconds != nil {
			return 0, 0, "a stop takes no watts or durationSeconds"
		}
		return 0, defaultControlSeconds, ""
	}
	if c.Watts == nil {
		return 0, 0, "watts is required"
	}
	seconds = defaultControlSeconds
	if c.DurationSeconds != nil {
		// Checked as an int64 before the narrowing to uint32.
		if *c.DurationSeconds < minControlSeconds || *c.DurationSeconds > maxControlSeconds {
			return 0, 0, "durationSeconds must be " + strconv.Itoa(minControlSeconds) + " to " + strconv.Itoa(maxControlSeconds)
		}
		seconds = uint32(*c.DurationSeconds)
	}
	return *c.Watts, seconds, ""
}

// controlFailure maps an embed error to a status and a fixed message. The
// message is never the error's own text.
func controlFailure(err error) (int, string) {
	switch {
	case errors.Is(err, sep2embed.ErrUnknownControlDevice):
		return http.StatusNotFound, "unknown device"
	case errors.Is(err, sep2embed.ErrControlValueInvalid):
		return http.StatusBadRequest, "watts is outside what a device control can carry"
	case errors.Is(err, sep2embed.ErrControlDurationInvalid):
		return http.StatusBadRequest, "duration is outside what the fleet policy allows"
	case errors.Is(err, sep2embed.ErrUnsupportedControlAttribute):
		return http.StatusBadRequest, "unsupported control"
	case errors.Is(err, sep2embed.ErrControlDeltaRateUnrepresentable):
		return http.StatusTooManyRequests, "too many controls for this device in one second; retry"
	default:
		return http.StatusInternalServerError, "control could not be issued"
	}
}

// controlStatusResponse is the status body, also returned by the POST.
type controlStatusResponse struct {
	ID              string `json:"id"`
	MRID            string `json:"mrid"`
	Watts           int64  `json:"watts"`
	Stop            bool   `json:"stop"`
	DurationSeconds uint32 `json:"durationSeconds"`
	StartedAt       int64  `json:"startedAt"`
	EndsAt          int64  `json:"endsAt"`
	Now             int64  `json:"now"`
	// ControlState is the served DERControl's state: scheduled, active,
	// cancelled, cancelled_randomized or superseded, or gone once it is no
	// longer served.
	ControlState string `json:"controlState"`
	// Received is true when the device posted a Received response for the
	// control; ResponseStatuses lists every status it posted.
	Received         bool  `json:"received"`
	ResponseStatuses []int `json:"responseStatuses"`
	// ReportCount counts the SoC reports at or after StartedAt; Reports
	// carries the newest maxStatusReports of them. The verdict judges only
	// those from the device's pickup of the control to EndsAt.
	ReportCount    int                   `json:"reportCount"`
	Reports        []outputPointResponse `json:"reports"`
	Verdict        string                `json:"verdict"`
	WatchPercent   *float64              `json:"watchPercent,omitempty"`
	WatchReachedAt *int64                `json:"watchReachedAt,omitempty"`
	Warning        string                `json:"warning,omitempty"`
}

func (s *Server) handleControlStatus(w http.ResponseWriter, r *http.Request) {
	rec, ok := s.controls.get(r.PathValue("id"))
	if !ok {
		writeJSON(w, http.StatusNotFound, errorResponse{"no such send"})
		return
	}
	var watch *float64
	if raw := r.URL.Query().Get("watch"); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(v) || v < 0 || v > 100 {
			writeJSON(w, http.StatusBadRequest, errorResponse{"watch must be a percent from 0 to 100"})
			return
		}
		watch = &v
	}
	st, err := s.controlStatus(r.Context(), rec, watch)
	if err != nil {
		log.Printf("adminui: watts control %s status: %v", logEsc(rec.id), logEsc(err))
		writeJSON(w, http.StatusInternalServerError, errorResponse{"control status unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, st)
}

// learnStop keeps the first time the send was seen no longer in force. A
// source without a dateTime falls back to the read time.
func (s *Server) learnStop(rec controlRecord, at, now int64) int64 {
	if at <= 0 {
		at = now
	}
	return s.controls.learnStoppedAt(rec.id, at)
}

func (s *Server) controlStatus(ctx context.Context, rec controlRecord, watch *float64) (controlStatusResponse, error) {
	now := s.now().Unix()
	state := "gone"
	snap, found, err := s.control.ControlSnapshot(ctx, rec.mrid, rec.controlID)
	if err != nil {
		return controlStatusResponse{}, err
	}
	if found {
		state = controlStateName(snap.CurrentStatus)
		if rec.controlMRID == "" {
			rec.controlMRID = snap.MRID
			s.controls.learnMRID(rec.id, snap.MRID)
		}
		if stoppedStatus(snap.CurrentStatus) {
			rec.stoppedAt = s.learnStop(rec, snap.DateTime, now)
		}
	} else if rec.controlMRID != "" && rec.stoppedAt == 0 {
		// The control left the store before any read saw it stop: the
		// retained record still holds its terminal status and time.
		if ended, ok := s.control.EndedControl(rec.controlMRID); ok && stoppedStatus(ended.CurrentStatus) {
			rec.stoppedAt = s.learnStop(rec, ended.DateTime, now)
		}
	}

	statuses := []int{}
	received := false
	var receivedAt int64
	if rec.controlMRID != "" {
		resps, err := s.control.ResponsesFor(ctx, rec.controlMRID, rec.start)
		if err != nil {
			return controlStatusResponse{}, err
		}
		seen := map[uint8]bool{}
		for _, rs := range resps {
			if !seen[rs.Status] {
				seen[rs.Status] = true
				statuses = append(statuses, int(rs.Status))
			}
			if rs.Status == sep2.ResponseStatusEventReceived {
				received = true
				if rs.CreatedDateTime > 0 && (receivedAt == 0 || rs.CreatedDateTime < receivedAt) {
					receivedAt = rs.CreatedDateTime
				}
			}
		}
		sort.Ints(statuses)
	}

	samples, _ := s.history.Series(telemetryhistory.SeriesKey{Object: rec.mrid, Attribute: socAttribute})
	_, reports := splitReports(samples, rec.start)
	from := judgedFrom(rec.start, receivedAt)
	baseline, inControl := splitReports(samples, from)
	judgedEnd, clock := rec.end, now
	if rec.stoppedAt > 0 && rec.stoppedAt < judgedEnd {
		// The not_moving window is counted to the stop, not to the read, so
		// a send superseded early stays waiting until its window has filled.
		judgedEnd, clock = rec.stoppedAt, min(now, rec.stoppedAt)
	}
	inControl = reportsThrough(inControl, judgedEnd)
	judged := judge(rec.watts, int64(rec.seconds), from, clock, baseline, inControl, watch)

	shown := reports
	if len(shown) > maxStatusReports {
		shown = shown[len(shown)-maxStatusReports:]
	}
	out := controlStatusResponse{
		ID: rec.id, MRID: rec.mrid, Watts: rec.watts, Stop: rec.watts == 0,
		DurationSeconds: rec.seconds, StartedAt: rec.start, EndsAt: rec.end, Now: now,
		ControlState: state, Received: received, ResponseStatuses: statuses,
		ReportCount: len(reports), Reports: append([]outputPointResponse{}, shown...),
		Verdict: judged.verdict, WatchPercent: watch, WatchReachedAt: judged.watchReachedAt,
		Warning: rec.warning,
	}
	return out, nil
}

// stoppedStatus reports whether an EventStatus.currentStatus means the
// control is no longer in force: cancelled, cancelled with randomization, or
// superseded by a newer control.
func stoppedStatus(status uint8) bool {
	switch status {
	case sep2.EventStatusCancelled, eventStatusCancelledRandomized, sep2.EventStatusSuperseded:
		return true
	}
	return false
}

// controlStateName names an EventStatus.currentStatus.
func controlStateName(status uint8) string {
	switch status {
	case sep2.EventStatusScheduled:
		return "scheduled"
	case sep2.EventStatusActive:
		return "active"
	case sep2.EventStatusCancelled:
		return "cancelled"
	case eventStatusCancelledRandomized:
		return "cancelled_randomized"
	case sep2.EventStatusSuperseded:
		return "superseded"
	default:
		return "status_" + strconv.Itoa(int(status))
	}
}

// judgedFrom is when the device could first have acted on the control: its
// first Received response, or controlPickupSeconds after the start when it
// posted none.
func judgedFrom(start, receivedAt int64) int64 {
	if receivedAt > 0 {
		return max(start, receivedAt)
	}
	return start + controlPickupSeconds
}

// reportsThrough drops the reports after end, when the follow-on or a newer
// control has taken over; reports are oldest first.
func reportsThrough(reports []outputPointResponse, end int64) []outputPointResponse {
	for i, p := range reports {
		if p.T > end {
			return reports[:i]
		}
	}
	return reports
}

// splitReports splits a series at start: the newest sample before it, if
// any, and every sample at or after it, oldest first.
func splitReports(samples []telemetryhistory.Sample, start int64) (baseline *float64, reports []outputPointResponse) {
	for _, sm := range samples {
		if math.IsNaN(sm.Value) || math.IsInf(sm.Value, 0) {
			continue
		}
		if sm.At < start {
			v := sm.Value
			baseline = &v
			continue
		}
		reports = append(reports, outputPointResponse{T: sm.At, V: sm.Value})
	}
	return baseline, reports
}

type judgement struct {
	verdict        string
	watchReachedAt *int64
}

// judge decides the verdict from what the device reported. Discharge (watts
// above 0) lowers the state of charge, charge raises it.
//
//   - reached: a report is at the limit (0 or 100) in the commanded
//     direction, or at the optional watch percent.
//   - moving, wrong_way: the latest two successive steps that are both in
//     or both against the commanded direction, counted from baseline when
//     there is one. A flat step neither sets nor clears it, so a device that
//     stops still reads as what it last did.
//   - not_moving: neither of those within notMovingSeconds or the duration,
//     whichever is shorter, counted from the first report (from `from`
//     while there is none).
//   - waiting: none of those yet.
//
// reports are those from `from` on, and baseline the newest before it.
func judge(watts, durationSeconds, from, now int64, baseline *float64, reports []outputPointResponse, watch *float64) judgement {
	if watts == 0 {
		return judgement{verdict: verdictStopped}
	}
	dir := -1.0 // discharge lowers the state of charge
	limit := 0.0
	if watts < 0 {
		dir, limit = 1, 100
	}
	atOrPast := func(v, target float64) bool { return (v-target)*dir >= 0 }

	var out judgement
	limitHit := false
	prev := baseline
	for _, p := range reports {
		if atOrPast(p.V, limit) {
			limitHit = true
		}
		// A watch is marked when a report crosses it. A level already past
		// it before this report (a watch set behind the start) is never
		// marked, so a device moving the wrong way cannot read as reaching it.
		if watch != nil && out.watchReachedAt == nil && atOrPast(p.V, *watch) && (prev == nil || !atOrPast(*prev, *watch)) {
			t := p.T
			out.watchReachedAt = &t
		}
		v := p.V
		prev = &v
	}
	if limitHit || out.watchReachedAt != nil {
		out.verdict = verdictReached
		return out
	}

	seq := make([]float64, 0, len(reports)+1)
	if baseline != nil {
		seq = append(seq, *baseline)
	}
	for _, p := range reports {
		seq = append(seq, p.V)
	}
	step := func(i int) float64 { // +1 in the commanded direction, -1 against, 0 flat
		switch d := (seq[i] - seq[i-1]) * dir; {
		case d > 0:
			return 1
		case d < 0:
			return -1
		}
		return 0
	}
	for i := 2; i < len(seq); i++ {
		switch a, b := step(i-1), step(i); {
		case a == 1 && b == 1:
			out.verdict = verdictMoving
		case a == -1 && b == -1:
			out.verdict = verdictWrongWay
		}
	}
	if out.verdict != "" {
		return out
	}

	anchor := from
	if len(reports) > 0 {
		anchor = reports[0].T
	}
	if now >= anchor+min(int64(notMovingSeconds), durationSeconds) {
		out.verdict = verdictNotMoving
	} else {
		out.verdict = verdictWaiting
	}
	return out
}

// controlAllPattern sends one control to every registered device.
const controlAllPattern = "POST /apps/soc/api/control/all"

type controlAllResult struct {
	MRID    string `json:"mrid"`
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	ID      string `json:"id,omitempty"`
	Error   string `json:"error,omitempty"`
	Warning string `json:"warning,omitempty"`
}

type controlAllResponse struct {
	Watts           int64              `json:"watts"`
	Stop            bool               `json:"stop"`
	DurationSeconds uint32             `json:"durationSeconds"`
	Total           int                `json:"total"`
	Succeeded       int                `json:"succeeded"`
	Failed          int                `json:"failed"`
	Results         []controlAllResult `json:"results"`
}

// allRequest is the all-devices POST body: a controlRequest without the mrid,
// so a body that names one is refused as an unknown field.
type allRequest struct {
	Watts           *int64 `json:"watts"`
	DurationSeconds *int64 `json:"durationSeconds"`
	Stop            bool   `json:"stop"`
}

// handleControlAll issues the same control to every registered device in one
// request. It takes one rate-limit token, and each device is sent through
// issueControl exactly as a single send would be, so a device that fails is
// reported in its own result and the others still go.
func (s *Server) handleControlAll(w http.ResponseWriter, r *http.Request) {
	if !s.controlLimit.allow(s.now()) {
		w.Header().Set("Retry-After", "1")
		writeJSON(w, http.StatusTooManyRequests, errorResponse{controlRateLimited})
		return
	}
	req, ok := decodeControlJSON[allRequest](w, r, "body must be a JSON object with watts, or stop")
	if !ok {
		return
	}
	// The shared checks run on a request naming a placeholder device; the
	// body itself cannot carry one.
	watts, seconds, msg := controlRequest{MRID: "all", Watts: req.Watts, DurationSeconds: req.DurationSeconds, Stop: req.Stop}.resolve()
	if msg != "" {
		writeJSON(w, http.StatusBadRequest, errorResponse{msg})
		return
	}
	devices := s.registry.Snapshot()
	if len(devices) == 0 {
		writeJSON(w, http.StatusNotFound, errorResponse{"no registered devices"})
		return
	}
	sort.SliceStable(devices, func(i, j int) bool {
		if devices[i].Name != devices[j].Name {
			return devices[i].Name < devices[j].Name
		}
		return devices[i].MRID < devices[j].MRID
	})

	out := controlAllResponse{Watts: watts, Stop: req.Stop, DurationSeconds: seconds,
		Total: len(devices), Results: make([]controlAllResult, 0, len(devices))}
	// The page aborts its fetch after 10 s; the loop must still reach every
	// device, or the fleet is left partly controlled.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), controlAllTimeout)
	defer cancel()
	var ids strings.Builder
	for i, d := range devices {
		res := controlAllResult{MRID: d.MRID, Name: d.Name}
		rec, warning, err := s.issueControl(ctx, d.MRID, watts, seconds)
		switch {
		case errors.Is(err, errNoStatusID):
			res.Error = "control issued but no status id could be made"
		case err != nil:
			code, msg := controlFailure(err)
			if code == http.StatusInternalServerError {
				log.Printf("adminui: watts control for %s refused: %v", logEsc(d.MRID), logEsc(err))
			}
			res.Error = msg
		default:
			res.OK, res.ID, res.Warning = true, rec.id, warning
		}
		if i > 0 {
			ids.WriteByte(',')
		}
		if res.OK {
			out.Succeeded++
			ids.WriteString(d.MRID + "=" + res.ID)
		} else {
			out.Failed++
			ids.WriteString(d.MRID + "=failed")
		}
		out.Results = append(out.Results, res)
	}

	// The route takes no credential, so this line is the only record of who
	// sent the controls.
	log.Printf("adminui: watts control accepted from %s: device=all devices=%d ok=%d watts=%s duration=%ss ids=%s",
		logEsc(remoteFrom(r.Context())), out.Total, out.Succeeded, logEsc(watts), logEsc(seconds), logEsc(ids.String()))
	writeJSON(w, http.StatusOK, out)
}
