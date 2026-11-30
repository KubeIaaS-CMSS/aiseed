module aiseed.ai/aiseed

go 1.26.11

require (
	github.com/coder/websocket v1.8.15
	github.com/glebarez/go-sqlite v1.23.0
	github.com/glebarez/sqlite v1.11.0
	github.com/go-chi/chi/v5 v5.5.0
	github.com/itchyny/gojq v0.12.20
	github.com/klauspost/compress v1.20.5
	github.com/libp2p/go-yamux/v5 v5.1.0
	go.starlark.net v0.0.0-20261021141710-4f4267fb140d
	golang.org/x/crypto v0.59.0
	golang.org/x/net v0.63.0
	golang.org/x/sys v0.50.0
	golang.org/x/term v0.48.0
	golang.org/x/tools v0.53.0
	gopkg.in/yaml.v3 v3.0.1
	gorm.io/gorm v1.31.2
	aiseed.ai/aiseed/pkg/extapi v0.0.0
	aiseed.ai/aiseed/pkg/pluginsdk v0.0.0
	modernc.org/sqlite v1.63.0
	pgregory.net/rapid v1.3.0
)

require (
	github.com/davecgh/go-spew v1.1.1 // indirect
	github.com/kr/pretty v0.1.0 // indirect
	gopkg.in/check.v1 v1.0.0-20180628173108-788fd7840127 // indirect
)

require (
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/itchyny/timefmt-go v0.1.9 // indirect
	github.com/jinzhu/inflection v1.0.0 // indirect
	github.com/jinzhu/now v1.1.5 // indirect
	github.com/libp2p/go-buffer-pool v0.1.0 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/mod v0.43.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	modernc.org/libc v1.82.14 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.13.1 // indirect
)

// pkg/extapi is a public module of its own (the plugin wire formats, which
// plugins import without the server); the server builds against this copy.
// Go applies replace directives only in the main module, so a module that
// depends on this one needs its own replace for pkg/extapi, or a go.work
// that uses this checkout (see pkg/extapi/README.md); requiring a tagged
// pkg/extapi/vX.Y.Z here replaces v0.0.0 before the module is published.
replace aiseed.ai/aiseed/pkg/extapi => ./pkg/extapi

// pkg/pluginsdk, what plugins are built with, is a module of its own for
// the same reason; the contract tests build a fake plugin against it.
replace aiseed.ai/aiseed/pkg/pluginsdk => ./pkg/pluginsdk
