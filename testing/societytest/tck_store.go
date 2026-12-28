package societytest

import (
	"github.com/eslizn/society/core/seam/storage"
	"github.com/eslizn/society/core/storage/memory"
)

// newTCKStore returns a fresh zero-dependency in-memory storage.Store for CoreSuite.
func newTCKStore() storage.Store {
	return memory.New()
}
