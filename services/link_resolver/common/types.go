package common

import (
	"errors"

	"github.com/webtor-io/web-ui/models"
)

// ErrNoMetadata: nobody in the swarm gave the torrent's metadata in the time
// a store of its magnet has. Most often there is no swarm.
var ErrNoMetadata = errors.New("no metadata for the magnet in time")

// CheckAvailabilityResult represents the result of availability check
type CheckAvailabilityResult struct {
	ServiceType models.StreamingBackendType `json:"service_type"`
	Cached      bool                        `json:"cached"`
}

// LinkResult represents the result of link resolution
type LinkResult struct {
	URL         string                      `json:"url"`
	ServiceType models.StreamingBackendType `json:"service_type"`
	Cached      bool                        `json:"cached"`
}
