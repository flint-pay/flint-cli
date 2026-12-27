//go:build !flint_cataloggen

package spec

import _ "embed"

// Keep the checked archive in read-only binary data without copying its
// compressed payload during startup.
//
//go:embed data/catalog.bin
var packedCatalog []byte

func init() { catalogData = packedCatalog }
