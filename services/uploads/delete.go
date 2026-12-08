package uploads

import (
	"context"

	"github.com/webtor-io/web-ui/services/api"
)

// ErrGone answers Seal for an upload whose directory the seeder no longer
// has. It is api.ErrUploadGone; it goes with this file once its callers ask
// the api client themselves.
var ErrGone = api.ErrUploadGone

// Delete deletes the upload id on the seeder through rest-api: api.DeleteUpload.
func (s *Service) Delete(ctx context.Context, id string) (tombstoned bool, err error) {
	return s.api.DeleteUpload(ctx, id)
}

// Seal closes the upload id for writes on the seeder through rest-api: api.SealUpload.
func (s *Service) Seal(ctx context.Context, id string) error {
	return s.api.SealUpload(ctx, id)
}
