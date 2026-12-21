package hub_test

import (
	"testing"

	"github.com/antoniojosev/amnesia/internal/hub"
	"github.com/antoniojosev/amnesia/internal/hub/hubtest"
)

func TestMemStoreConformidad(t *testing.T) {
	hubtest.Store(t, func(*testing.T) hub.Store { return hub.NewMemStore() })
}
