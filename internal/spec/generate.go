package spec

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/klauspost/compress/zstd"
)

// BuildCatalog derives metadata and byte ranges from the reviewed snapshot.
// Command sections are supplied by the CLI registry builder, including overlays.
func BuildCatalog(snapshot []byte, commands map[string][]byte, commandGroups map[string][]string, operationCommands map[string]string) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(snapshot, &doc); err != nil {
		return nil, err
	}
	var version string
	if err := json.Unmarshal(doc["x-flint-api-version"], &version); err != nil || version == "" {
		return nil, fmt.Errorf("snapshot has no Flint API version")
	}
	digest := sha256.Sum256(snapshot)
	pin, err := readPin()
	if err != nil {
		return nil, err
	}
	if hex.EncodeToString(digest[:]) != pin.SHA256 {
		return nil, fmt.Errorf("snapshot differs from the reviewed provenance pin")
	}
	index := directory{
		APIVersion: version, SnapshotSHA256: pin.SHA256, SnapshotSize: len(snapshot),
		CommandGroups: commandGroups, OperationCommands: operationCommands, Frames: map[string]frame{},
		Operations: map[string]span{}, Schemas: map[string]span{},
	}
	rootRanges, err := objectRanges(snapshot, 0)
	if err != nil {
		return nil, err
	}
	componentRange := rootRanges["components"]
	componentRanges, err := objectRanges(snapshot[componentRange[0]:componentRange[1]], componentRange[0])
	if err != nil {
		return nil, err
	}
	schemaRange := componentRanges["schemas"]
	index.Schemas, err = objectRanges(snapshot[schemaRange[0]:schemaRange[1]], schemaRange[0])
	if err != nil {
		return nil, err
	}
	pathRange := rootRanges["paths"]
	pathRanges, err := objectRanges(snapshot[pathRange[0]:pathRange[1]], pathRange[0])
	if err != nil {
		return nil, err
	}
	operationRanges := map[string]map[string]span{}
	for path, span := range pathRanges {
		methods, err := objectRanges(snapshot[span[0]:span[1]], span[0])
		if err != nil {
			return nil, err
		}
		operationRanges[path] = methods
	}

	var paths map[string]map[string]json.RawMessage
	if err := json.Unmarshal(doc["paths"], &paths); err != nil {
		return nil, err
	}
	// Keep only operation metadata consumed by the tree, scope policy and opindex.
	for path, methods := range paths {
		for method, raw := range methods {
			var op map[string]json.RawMessage
			if err := json.Unmarshal(raw, &op); err != nil {
				return nil, err
			}
			var id string
			if op["operationId"] == nil {
				continue
			}
			if err := json.Unmarshal(op["operationId"], &id); err != nil || id == "" {
				return nil, fmt.Errorf("invalid operation ID for %s %s", method, path)
			}
			if _, exists := index.Operations[id]; exists {
				return nil, fmt.Errorf("duplicate operation ID %q", id)
			}
			index.Operations[id] = operationRanges[path][method]
			delete(op, "requestBody")
			delete(op, "responses")
			if rawParams, ok := op["parameters"]; ok {
				var params []map[string]json.RawMessage
				if err := json.Unmarshal(rawParams, &params); err != nil {
					return nil, fmt.Errorf("read %s parameters: %w", id, err)
				}
				for _, param := range params {
					delete(param, "schema")
					delete(param, "description")
					delete(param, "example")
					delete(param, "examples")
				}
				op["parameters"], _ = json.Marshal(params)
			}
			methods[method], _ = json.Marshal(op)
		}
	}
	doc["paths"], _ = json.Marshal(paths)
	var webhooks map[string]map[string]json.RawMessage
	if err := json.Unmarshal(doc["webhooks"], &webhooks); err != nil {
		return nil, err
	}
	for _, methods := range webhooks {
		for method, raw := range methods {
			var op map[string]json.RawMessage
			_ = json.Unmarshal(raw, &op)
			for key := range op {
				if key != "summary" && key != "description" {
					delete(op, key)
				}
			}
			methods[method], _ = json.Marshal(op)
		}
	}
	doc["webhooks"], _ = json.Marshal(webhooks)
	delete(doc, "components")
	var eventMetadata map[string]json.RawMessage
	if err := json.Unmarshal(doc["x-flint-webhooks"], &eventMetadata); err != nil {
		return nil, err
	}
	for key := range eventMetadata {
		switch key {
		case "signing", "retry_policy", "secret_rotation":
		default:
			delete(eventMetadata, key)
		}
	}
	doc["x-flint-webhooks"], _ = json.Marshal(eventMetadata)
	delete(doc, "x-flint-event-schemas")
	if len(index.Operations) != pin.OperationCount {
		return nil, fmt.Errorf("unexpected operation count in snapshot")
	}
	metadata, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(10)), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	defer encoder.Close()
	var payload []byte
	add := func(name string, raw []byte) {
		start := len(payload)
		payload = encoder.EncodeAll(raw, payload)
		index.Frames[name] = frame{Offset: start, Length: len(payload) - start, Size: len(raw)}
	}
	add("metadata", metadata)
	for start := 0; start < len(snapshot); start += pageSize {
		add(pageName(start/pageSize), snapshot[start:min(start+pageSize, len(snapshot))])
	}
	for _, name := range slices.Sorted(maps.Keys(commands)) {
		add(name, commands[name])
	}
	manifest, err := json.Marshal(index)
	if err != nil {
		return nil, err
	}
	header := append([]byte(magic), byte(formatVersion))
	result := binary.BigEndian.AppendUint32(header, uint32(len(manifest)))
	result = append(result, manifest...)
	result = append(result, payload...)
	digest = sha256.Sum256(result)
	pin.CatalogSHA256 = hex.EncodeToString(digest[:])
	if _, err := openCatalog(result, pin); err != nil {
		return nil, fmt.Errorf("verify generated catalog: %w", err)
	}
	return result, nil
}

// CatalogProvenance preserves the reviewed snapshot metadata and updates the
// digest of the generated archive.
func CatalogProvenance(catalog []byte) ([]byte, error) {
	var provenance map[string]json.RawMessage
	if err := json.Unmarshal(provenanceJSON, &provenance); err != nil {
		return nil, err
	}
	digest := sha256.Sum256(catalog)
	provenance["catalog_sha256"], _ = json.Marshal(hex.EncodeToString(digest[:]))
	raw, err := json.MarshalIndent(provenance, "", "  ")
	return append(raw, '\n'), err
}

// Decoder offsets give exact ranges in linear time. Searching each raw value
// through the whole snapshot makes race-instrumented parity checks quadratic.
func objectRanges(source []byte, base int) (map[string]span, error) {
	decoder := json.NewDecoder(bytes.NewReader(source))
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if token != json.Delim('{') {
		return nil, fmt.Errorf("expected snapshot object at %d", base)
	}
	result := map[string]span{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, ok := token.(string)
		if !ok {
			return nil, fmt.Errorf("expected snapshot key at %d", base+int(decoder.InputOffset()))
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		end := base + int(decoder.InputOffset())
		if _, exists := result[key]; exists {
			return nil, fmt.Errorf("duplicate snapshot key %q", key)
		}
		result[key] = span{end - len(value), end}
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	return result, nil
}
