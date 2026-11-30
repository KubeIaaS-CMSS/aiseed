package imagecatalog

import (
	"aiseed.ai/aiseed/internal/server/imagecatalog/pullref"
)

// The reference vocabulary lives in the pullref leaf package so the lower
// store layer can share one implementation. These aliases keep the catalog's
// own vocabulary stable for its callers.
const (
	SourceQuay        = pullref.SourceQuay
	SourceHuaweiCloud = pullref.SourceHuaweiCloud
	SourceDefault     = pullref.SourceDefault
)

// SameImageRef reports whether two references name the same image (see
// pullref.SameRef).
func SameImageRef(a, b string) bool { return pullref.SameRef(a, b) }
