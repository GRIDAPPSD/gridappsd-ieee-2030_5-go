package sep2embed

import (
	"github.com/GRIDAPPSD/ieee-2030_5-server-go/pkg/sep2server"
	"github.com/GRIDAPPSD/ieee-2030_5-server-go/pkg/sep2srv/assembly"
)

// newStores returns the server's own baseline store set: every resource store
// is in memory with no persistence path, so BuildProtocolRouter mounts the
// full route set. The baseline is used whole rather than rebuilt field by
// field because the commitment ledger, the lifecycle stores and the program
// write owner live in server-internal packages and are bound to the other
// stores of the set. A ledger taken from one set and attached to another
// would check stores nothing writes to.
//
// The EndDevice index assignments last one process lifetime, so a bridge
// restart re-addresses the fleet; a stale URL is denied by the ownership gate,
// never served. Persistence would use memory.NewEndDeviceIndexWithPersistence.
//
// RegistrationPolicy is left at its zero value: no PIN or pollRate
// provisioning (see its doc comment on assembly.Stores).
func newStores() *assembly.Stores {
	return sep2server.NewStores()
}
