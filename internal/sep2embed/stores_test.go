package sep2embed

import (
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/GRIDAPPSD/gridappsd-ieee-2030_5-go/internal/registry"
	"github.com/GRIDAPPSD/ieee-2030_5-core-go/pkg/sep2"
	"github.com/GRIDAPPSD/ieee-2030_5-server-go/pkg/sep2srv/assembly"
	"github.com/GRIDAPPSD/ieee-2030_5-server-go/pkg/store"
)

// captureLog routes the process log into a buffer for the rest of the test.
// Not for parallel tests: the standard logger's output is global.
func captureLog(t *testing.T) *syncBuffer {
	t.Helper()
	buf := &syncBuffer{}
	log.SetOutput(buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return buf
}

// A nil ReadingSets answers 500 on the reading-set routes and a nil DERWrites
// leaves the program write routes unmounted, with nothing failing at startup.
func TestNewStoresWiresReadingHierarchyAndProgramWriteOwner(t *testing.T) {
	st := newStores()
	ctx := context.Background()

	if st.DERWrites == nil {
		t.Fatal("DERWrites is nil: the admin plane refuses the set and the program write routes are unmounted")
	}

	if st.ReadingSets == nil {
		t.Fatal("ReadingSets is nil: the reading-set routes answer 500")
	}

	set := sep2.ReadingSet{}
	set.Href = "/upt/u1/mr/m1/rs/s1"
	if err := st.ReadingSets.Create(ctx, "u1/m1", "s1", set); err != nil {
		t.Fatalf("create ReadingSet under its meter reading: %v", err)
	}
	got, err := st.ReadingSets.Get(ctx, "u1/m1", "s1")
	if err != nil {
		t.Fatalf("get ReadingSet under its meter reading: %v", err)
	}
	if got.Href != set.Href {
		t.Errorf("ReadingSet href = %q, want %q", got.Href, set.Href)
	}
	if _, err := st.ReadingSets.Get(ctx, "u2/m1", "s1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ReadingSet read under another usage point: err = %v, want ErrNotFound", err)
	}

	rt := sep2.ReadingType{}
	if err := st.ReadingTypes.Create(ctx, "u1", "m1", rt); err != nil {
		t.Fatalf("create ReadingType under its usage point: %v", err)
	}
	if _, err := st.ReadingTypes.Get(ctx, "u1", "m1"); err != nil {
		t.Errorf("get ReadingType under its usage point: %v", err)
	}
	if _, err := st.ReadingTypes.Get(ctx, "u2", "m1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ReadingType read under another usage point: err = %v, want ErrNotFound", err)
	}
}

// An absent store makes the assembly log a warning and degrade quietly: a nil
// DERControlLifecycles or FlowReservationResponseLifecycles makes an answered
// flow reservation cancel answer 500, a nil FlowReservationAnswers leaves
// answer records behind, and a nil EndDeviceManagers is refused on every read
// of it. The CommitmentLedger is the one store left nil on purpose (grants fail
// closed), so it is asserted nil; the assembly logs no warning for it.
// Not parallel: it captures the process log.
func TestNewEmbedBuildsRouterWithoutAbsentStoreWarnings(t *testing.T) {
	buf := captureLog(t)

	e, err := New(context.Background(), Config{
		Addr:                   "127.0.0.1:0",
		CertDir:                t.TempDir(),
		ResolveRegistrationPIN: testResolvePIN,
	}, registry.New())
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	st := e.Stores()
	fields := []struct {
		name string
		set  bool
	}{
		{"EndDeviceManagers", st.EndDeviceManagers != nil},
		{"DERControlLifecycles", st.DERControlLifecycles != nil},
		{"FlowReservationResponseLifecycles", st.FlowReservationResponseLifecycles != nil},
		{"FlowReservationAnswers", st.FlowReservationAnswers != nil},
	}
	for _, f := range fields {
		if !f.set {
			t.Errorf("Stores.%s is nil", f.name)
		}
	}
	if st.CommitmentLedger != nil {
		t.Error("Stores.CommitmentLedger is wired: a deadline fallback would grant reservations unchecked")
	}
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, "is not wired") || strings.Contains(line, "store is absent") {
			t.Errorf("startup warned about an absent store: %s", line)
		}
	}
}

// With the server's own ledger wired, a request whose deadline passes is
// granted by the fallback with nobody having answered it. The bridge has no
// operator answer route, so the store set must leave the grant check failing
// closed: a denial (duration 0) and a log line saying why.
// Not parallel: it captures the process log.
func TestNewStoresDeniesFlowReservationAtDeadline(t *testing.T) {
	buf := captureLog(t)
	st := newStores()
	ctx := context.Background()

	// The fleet resolver needs the EndDevice, and without it the denial would
	// come from the failed lookup rather than from the absent ledger.
	dev := sep2.EndDevice{LFDI: "lfdi-e1"}
	dev.Href = "/edev/e1"
	if err := st.EndDevices.Create(ctx, "e1", dev); err != nil {
		t.Fatalf("create EndDevice: %v", err)
	}

	// The request starts now, so the fallback timer fires at once.
	start := time.Now().Unix()
	frq := sep2.FlowReservationRequest{CreationTime: start}
	frq.MRID = "frq-1"
	frq.IntervalRequested = &sep2.DateTimeInterval{Start: start, Duration: 600}
	if err := st.FlowReservationRequests.Create(ctx, "e1", "frq1", frq); err != nil {
		t.Fatalf("create FlowReservationRequest: %v", err)
	}

	q := assembly.NewFlowReservationQueue(st, nil, time.Minute, nil)
	t.Cleanup(q.Close)
	q.Submit("e1", "frq1", frq, start)

	var frp sep2.FlowReservationResponse
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err := st.FlowReservationResponses.Get(ctx, "e1", "frq1")
		if err == nil {
			frp = got
			break
		}
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("get FlowReservationResponse: %v", err)
		}
		if time.Now().After(deadline) {
			t.Fatal("no FlowReservationResponse after the deadline fallback")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if frp.Interval == nil {
		t.Fatal("response has no interval")
	}
	if frp.Interval.Duration != 0 {
		t.Errorf("response duration = %d, want 0 (denied)", frp.Interval.Duration)
	}
	if frp.Subject != "frq-1" {
		t.Errorf("response subject = %q, want %q", frp.Subject, "frq-1")
	}
	if !strings.Contains(buf.String(), "commitment: no ledger wired") ||
		!strings.Contains(buf.String(), "denying") {
		t.Errorf("denial was not logged; log:\n%s", buf.String())
	}
}
