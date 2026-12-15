package sep2embed

import (
	"context"
	"errors"
	"testing"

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
