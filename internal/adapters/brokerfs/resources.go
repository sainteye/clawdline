package brokerfs

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/resourcefs"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/domain/taskresource"
)

// Resources binds the broker's filesystem operations to the resource adapter.
type Resources struct{}

func (Resources) OpenManaged(path string) (*taskresources.Service, error) {
	root, err := resourcefs.Open(path)
	if err != nil {
		return nil, err
	}
	return &taskresources.Service{FS: root}, nil
}
func (Resources) InspectLegacyScratch(ctx context.Context, path string) (taskresource.Snapshot, error) {
	return resourcefs.InspectLegacyScratch(ctx, path)
}
func (Resources) InspectLegacyArtifacts(ctx context.Context, path string) (taskresource.Snapshot, error) {
	return resourcefs.InspectLegacyArtifacts(ctx, path)
}
func (Resources) LegacySize(ctx context.Context, path string) (int64, error) {
	return resourcefs.LegacySize(ctx, path)
}
func (Resources) Manifest(ctx context.Context, path string) (taskresource.Snapshot, error) {
	return resourcefs.Manifest(ctx, path)
}
func (Resources) RemoveReviewedLegacyScratch(ctx context.Context, parentDir, name, expectedDigest string) error {
	return resourcefs.RemoveReviewedLegacyScratch(ctx, parentDir, name, expectedDigest)
}
func (Resources) UsePresence(ctx context.Context, path string) string {
	return resourcefs.UsePresence(ctx, path)
}
