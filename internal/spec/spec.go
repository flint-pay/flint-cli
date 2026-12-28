package spec

import (
	"cmp"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// A catalog from a different snapshot fails even when its bytes are intact.
//
//go:embed provenance.json
var provenanceJSON []byte

// The standalone generator compiles without the previous catalog.
var catalogData []byte

const (
	magic         = "FLINTCAT"
	formatVersion = 2
	headerSize    = len(magic) + 1
	pageSize      = 256 << 10
	maxFrameSize  = 8 << 20
	maxSpecSize   = 128 << 20
	maxIndexSize  = 4 << 20
)

type span [2]int

type frame struct {
	Offset int `json:"offset"`
	Length int `json:"length"`
	Size   int `json:"size"`
}

// The header is followed by the big-endian JSON directory length, directory,
// and concatenated Zstandard frames. Frame offsets are relative to the start
// of the frame data.
type directory struct {
	APIVersion        string              `json:"api_version"`
	SnapshotSHA256    string              `json:"snapshot_sha256"`
	SnapshotSize      int                 `json:"snapshot_size"`
	Frames            map[string]frame    `json:"frames"`
	CommandGroups     map[string][]string `json:"command_groups"`
	OperationCommands map[string]string   `json:"operation_commands"`
	Operations        map[string]span     `json:"operations"`
	Schemas           map[string]span     `json:"schemas"`
}

type provenancePin struct {
	CatalogSHA256  string `json:"catalog_sha256"`
	SHA256         string `json:"sha256"`
	OperationCount int    `json:"operation_count"`
}

func readPin() (provenancePin, error) {
	var pin provenancePin
	err := json.Unmarshal(provenanceJSON, &pin)
	return pin, err
}

type catalog struct {
	directory
	payload []byte
	pages   []func() []byte
}

var embedded = sync.OnceValues(func() (*catalog, error) {
	pin, err := readPin()
	if err != nil {
		return nil, err
	}
	return openCatalog(catalogData, pin)
})

// CheckCatalog gates CLI startup, including local commands that send requests.
// Release builds independently carry the hash of the reviewed OpenAPI input.
func CheckCatalog(buildHash string) error {
	c, err := embedded()
	if err != nil {
		return err
	}
	if buildHash != "" && buildHash != "development" && buildHash != c.SnapshotSHA256 {
		return fmt.Errorf("catalog does not match the build's schema hash")
	}
	return nil
}

func openCatalog(data []byte, pin provenancePin) (*catalog, error) {
	if len(data) < headerSize+4 || string(data[:len(magic)]) != magic || data[len(magic)] != formatVersion {
		return nil, fmt.Errorf("missing or unsupported catalog format")
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != pin.CatalogSHA256 {
		return nil, fmt.Errorf("catalog does not match the verified archive pin")
	}
	body := data[headerSize+4:]
	size := int(binary.BigEndian.Uint32(data[headerSize:]))
	if size <= 0 || size > maxIndexSize || size > len(body) {
		return nil, fmt.Errorf("invalid catalog directory length")
	}
	c := &catalog{payload: body[size:]}
	if err := json.Unmarshal(body[:size], &c.directory); err != nil {
		return nil, fmt.Errorf("invalid catalog directory: %w", err)
	}
	if c.APIVersion == "" || len(pin.SHA256) != 2*sha256.Size || c.SnapshotSHA256 != pin.SHA256 || len(c.Operations) != pin.OperationCount ||
		c.SnapshotSize <= 0 || c.SnapshotSize > maxSpecSize || len(c.Schemas) == 0 {
		return nil, fmt.Errorf("catalog does not match the reviewed snapshot")
	}
	frames := make([]frame, 0, len(c.Frames))
	for _, entry := range c.Frames {
		if entry.Length <= 0 || entry.Size <= 0 || entry.Size > maxFrameSize {
			return nil, fmt.Errorf("invalid catalog section size")
		}
		frames = append(frames, entry)
	}
	slices.SortFunc(frames, func(a, b frame) int { return cmp.Compare(a.Offset, b.Offset) })
	end := 0
	for _, entry := range frames {
		if entry.Offset != end || entry.Length > len(c.payload)-end {
			return nil, fmt.Errorf("invalid catalog section range")
		}
		end += entry.Length
	}
	if end != len(c.payload) || c.Frames["metadata"].Size == 0 || c.Frames["commands/local"].Size == 0 || len(c.CommandGroups) == 0 {
		return nil, fmt.Errorf("missing catalog section")
	}
	for _, groups := range c.CommandGroups {
		for _, name := range groups {
			if c.Frames[name].Size == 0 {
				return nil, fmt.Errorf("missing catalog command group")
			}
		}
	}
	c.pages = make([]func() []byte, (c.SnapshotSize+pageSize-1)/pageSize)
	for i := range c.pages {
		name := pageName(i)
		if c.Frames[name].Size != min(pageSize, c.SnapshotSize-i*pageSize) {
			return nil, fmt.Errorf("missing or invalid catalog snapshot page")
		}
		c.pages[i] = sync.OnceValue(func() []byte { return c.read(name) })
	}
	for _, ranges := range []map[string]span{c.Operations, c.Schemas} {
		for _, r := range ranges {
			if r[0] < 0 || r[1] <= r[0] || r[1] > c.SnapshotSize {
				return nil, fmt.Errorf("invalid catalog snapshot range")
			}
		}
	}
	return c, nil
}

func requireCatalog() *catalog {
	c, err := embedded()
	if err != nil {
		panic(err)
	}
	return c
}

func pageName(page int) string { return "snapshot/" + strconv.Itoa(page) }

var decoder = sync.OnceValue(func() *zstd.Decoder {
	d, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(maxFrameSize), zstd.WithDecodeAllCapLimit(true))
	if err != nil {
		panic(err)
	}
	return d
})

func (c *catalog) read(name string) []byte {
	return c.appendFrame(nil, name)
}

func (c *catalog) appendFrame(dst []byte, name string) []byte {
	entry, ok := c.Frames[name]
	if !ok {
		panic("missing embedded catalog section")
	}
	start := len(dst)
	dst = slices.Grow(dst, entry.Size)
	raw, err := decoder().DecodeAll(c.payload[entry.Offset:entry.Offset+entry.Length], dst[:start:start+entry.Size])
	if err != nil || len(raw) != start+entry.Size {
		panic("invalid embedded catalog section")
	}
	// Limit the decoder to one frame, but keep room for the remaining pages.
	return dst[:len(raw)]
}

// Section decodes a required section of the validated embedded catalog.
func Section(name string) []byte { return requireCatalog().read(name) }

func CommandSections() []string {
	var sections []string
	for name := range maps.Keys(requireCatalog().Frames) {
		if strings.HasPrefix(name, "commands/") {
			sections = append(sections, name)
		}
	}
	slices.Sort(sections)
	return sections
}

func OperationCommand(id string) string { return requireCatalog().OperationCommands[id] }

func CommandGroups(top string) []string { return slices.Clone(requireCatalog().CommandGroups[top]) }
func APIVersion() string                { return requireCatalog().APIVersion }
func SnapshotHash() string              { return requireCatalog().SnapshotSHA256 }

// OpenAPI recovers the byte-for-byte reviewed OpenAPI snapshot. Callers must
// treat the returned bytes as read-only.
func OpenAPI() []byte { return snapshot() }

var snapshot = sync.OnceValue(func() []byte {
	c := requireCatalog()
	raw := make([]byte, 0, c.SnapshotSize)
	for i := range c.pages {
		raw = c.appendFrame(raw, pageName(i))
	}
	digest := sha256.Sum256(raw)
	if fmt.Sprintf("%x", digest) != c.SnapshotSHA256 {
		panic("embedded snapshot hash mismatch")
	}
	return raw
})

func Operation(id string, dst any) bool {
	c := requireCatalog()
	return c.decode(c.Operations, id, dst)
}

func SchemaNames() []string {
	return slices.Sorted(maps.Keys(requireCatalog().Schemas))
}

func Schema(name string, dst any) bool {
	c := requireCatalog()
	return c.decode(c.Schemas, name, dst)
}

func (c *catalog) decode(ranges map[string]span, key string, dst any) bool {
	r, ok := ranges[key]
	if !ok {
		return false
	}
	first, last := r[0]/pageSize, (r[1]-1)/pageSize
	page := c.pages[first]()
	var raw []byte
	if first == last {
		start := r[0] % pageSize
		raw = page[start : start+r[1]-r[0]]
	} else {
		raw = make([]byte, r[1]-r[0])
		n := copy(raw, page[r[0]%pageSize:])
		for i := first + 1; i <= last; i++ {
			n += copy(raw[n:], c.pages[i]())
		}
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		panic("invalid embedded catalog snapshot value")
	}
	return true
}
