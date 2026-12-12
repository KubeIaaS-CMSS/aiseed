package planning

import (
	"errors"
	"fmt"
	"strings"

	"aiseed.ai/aiseed/internal/accelerator"
	enginenames "aiseed.ai/aiseed/internal/engines"
	"aiseed.ai/aiseed/internal/server/deploy"
	"aiseed.ai/aiseed/internal/server/store"
)

// ImageRefReader is the read a launch needs to find its image's catalog row;
// *store.Store satisfies it.
type ImageRefReader interface {
	ResolveImageRef(ref string) (*store.Image, error)
}

// ImageCatalogReadError distinguishes a failed capability lookup from an
// unknown image. Callers can retain an infrastructure error's HTTP semantics.
type ImageCatalogReadError struct{ Err error }

func (e *ImageCatalogReadError) Error() string {
	return fmt.Sprintf("read image capabilities: %v", e.Err)
}
func (e *ImageCatalogReadError) Unwrap() error { return e.Err }

// ImageKVOffloadOf is what the catalog row of a launch's image declares about
// the engine's native KV offload (ADR 0096). An image the catalog does not
// have, or a row that declares nothing, yields the zero value, which leaves
// the launch as it was.
func ImageKVOffloadOf(images ImageRefReader, ref string) (deploy.ImageKVOffload, error) {
	lookup := lookupCatalogImage(images, ref)
	return lookup.kvOffload(), lookup.err
}

// catalogImageLookup is one read of a launch's image from the catalog. A
// launch plan needs several facts of the row (its size, its node cache
// record, its KV offload declaration) and reads it once for all of them.
type catalogImageLookup struct {
	ref   string
	image *store.Image
	err   error
}

func lookupCatalogImage(images ImageRefReader, ref string) *catalogImageLookup {
	lookup := &catalogImageLookup{ref: strings.TrimSpace(ref)}
	if images == nil || lookup.ref == "" {
		return lookup
	}
	if row, err := images.ResolveImageRef(lookup.ref); err == nil {
		lookup.image = row
	} else if !errors.Is(err, store.ErrNotFound) {
		lookup.err = &ImageCatalogReadError{Err: err}
	}
	return lookup
}

// row is the catalog row the lookup read, nil when it read none: the catalog
// has no such image, or the plan had no store to read it from.
func (l *catalogImageLookup) row() *store.Image {
	if l == nil {
		return nil
	}
	return l.image
}

func (l *catalogImageLookup) sizeBytes() int64 {
	if row := l.row(); row != nil && row.SizeBytes > 0 {
		return row.SizeBytes
	}
	return 0
}

func (l *catalogImageLookup) kvOffload() deploy.ImageKVOffload {
	if l == nil || l.image == nil {
		return deploy.ImageKVOffload{}
	}
	return deploy.ImageKVOffload{
		Image:         l.ref,
		MemoryTier:    enginenames.KVTierSupport(l.image.KVMemoryTier),
		DiskTier:      enginenames.KVTierSupport(l.image.KVDiskTier),
		NeedsHMAOff:   l.image.KVNeedsHMAOff,
		DiskMinKernel: l.image.KVDiskMinKernel,
	}
}

// ImageCapabilitiesOf reads the deployment policy for an explicitly selected image.
func ImageCapabilitiesOf(images ImageRefReader, ref string) (deploy.ImageCapabilities, error) {
	lookup := lookupCatalogImage(images, ref)
	return lookup.capabilities(), lookup.err
}

func (l *catalogImageLookup) capabilities() deploy.ImageCapabilities {
	if l.row() == nil {
		return deploy.ImageCapabilities{}
	}
	return deploy.ImageCapabilities{
		KVOffload:     l.kvOffload(),
		DGPUSupported: l.image.DGPUSupported,
		Vendor:        accelerator.VendorBrand(accelerator.FrameworkVendor(l.image.Framework)),
	}
}
