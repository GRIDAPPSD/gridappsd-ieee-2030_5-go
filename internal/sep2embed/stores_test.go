package sep2embed

import (
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/GRIDAPPSD/gridappsd-ieee-2030_5-go/internal/registry"
	"github.com/GRIDAPPSD/ieee-2030_5-core-go/pkg/sep2"
	"github.com/GRIDAPPSD/ieee-2030_5-server-go/pkg/store"
)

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
	buf := &syncBuffer{}
	log.SetOutput(buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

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
