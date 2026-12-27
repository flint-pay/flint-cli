package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	apispec "github.com/flint-pay/flint-cli/internal/spec"
)

//go:generate go run -tags flint_cataloggen ../../cmd/flint-catalog ../spec/openapi.json ../spec/data/catalog.bin ../spec/provenance.json

// Command's public JSON deliberately omits renderer and discovery controls.
// Preserve those and generated argument markers in the private build artifact.
type startupCommand struct {
	*Command
	Render    string `json:"render_internal,omitempty"`
	MCPHidden bool   `json:"mcp_hidden_internal,omitempty"`
	Generated []bool `json:"generated_arguments_internal,omitempty"`
}

// GenerateCatalog runs in the standalone generator process. Seed the full
// snapshot reader before building commands, so regeneration never reads a
// previous catalog.
func GenerateCatalog(source, path, provenancePath string) error {
	snapshot, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	loadSnapshot(snapshot)
	if openAPIErr != nil {
		return openAPIErr
	}
	raw, err := packRegistry(snapshot)
	if err != nil {
		return err
	}
	provenance, err := apispec.CatalogProvenance(raw)
	if err != nil {
		return err
	}
	if err := writeCatalogFile(path, raw); err != nil {
		return err
	}
	return writeCatalogFile(provenancePath, provenance)
}

func writeCatalogFile(path string, raw []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".catalog-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(raw); err == nil {
		err = file.Chmod(0644)
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func packRegistry(snapshot []byte) ([]byte, error) {
	registry := newRegistryFromSnapshot(true)
	sections := map[string][]startupCommand{}
	groups := map[string][]string{}
	operationCommands := map[string]string{}
	for _, cmd := range registry.Commands {
		if cmd.OperationID != "" && operationCommands[cmd.OperationID] == "" {
			operationCommands[cmd.OperationID] = cmd.Name
		}
		section := "commands/local"
		if !cmd.Local {
			section = "commands/api/" + cmd.Path[1]
		}
		for _, path := range append([][]string{cmd.Path}, cmd.AliasPaths...) {
			top := path[1]
			if !slices.Contains(groups[top], section) {
				groups[top] = append(groups[top], section)
			}
		}
		flags := make([]bool, len(cmd.Arguments))
		for i, arg := range cmd.Arguments {
			flags[i] = arg.bodyGenerated
		}
		sections[section] = append(sections[section], startupCommand{cmd, cmd.Render, cmd.MCPHidden, flags})
	}
	encoded := make(map[string][]byte, len(sections))
	for name, commands := range sections {
		raw, err := json.Marshal(commands)
		if err != nil {
			return nil, err
		}
		encoded[name] = raw
	}
	return apispec.BuildCatalog(snapshot, encoded, groups, operationCommands)
}

func newRegistry(includeAPI bool) *Registry { return indexedRegistry(includeAPI) }

// Catalogs are immutable. Both partial resolution and full registry loading
// clone their commands before handing them to a caller.
var commandSections sync.Map

func catalogCommands(section string) []*Command {
	load, _ := commandSections.LoadOrStore(section, sync.OnceValue(func() []*Command {
		return decodeStartupCommands(apispec.Section(section))
	}))
	return load.(func() []*Command)()
}

func startupLocalCommands() []*Command { return catalogCommands("commands/local") }

var startupCommands = sync.OnceValue(func() []*Command {
	names := apispec.CommandSections()
	var commands []*Command
	for _, name := range names {
		commands = append(commands, catalogCommands(name)...)
	}
	sort.Slice(commands, func(i, j int) bool { return commands[i].Name < commands[j].Name })
	return commands
})

// Resolve a command from the shards covering its first word, including aliases.
// Groups and suggestions still go through the complete command tree.
func resolveCatalogCommand(words []string) CommandResolution {
	normalized := commandWords(words)
	if len(normalized) == 0 {
		return CommandResolution{}
	}
	var commands []*Command
	for _, section := range apispec.CommandGroups(normalized[0]) {
		commands = append(commands, catalogCommands(section)...)
	}
	sort.Slice(commands, func(i, j int) bool { return commands[i].Name < commands[j].Name })
	tree := CommandTree{byWords: make(map[string]*Command, len(commands))}
	for _, cmd := range commands {
		tree.indexWords(cmd)
	}
	result := tree.resolveCommand(words)
	if result.Command != nil {
		result.Command = cloneStartupCommand(result.Command)
	}
	return result
}

func decodeStartupCommands(raw json.RawMessage) []*Command {
	var stored []startupCommand
	if err := json.Unmarshal(raw, &stored); err != nil {
		panic(err)
	}
	commands := make([]*Command, len(stored))
	for i, entry := range stored {
		cmd := entry.Command
		cmd.Render, cmd.MCPHidden = entry.Render, entry.MCPHidden
		for n, generated := range entry.Generated {
			cmd.Arguments[n].bodyGenerated = generated
		}
		commands[i] = cmd
	}
	return commands
}

func indexedRegistry(includeAPI bool) *Registry {
	var commands []*Command
	if includeAPI {
		commands = startupCommands()
	} else {
		commands = startupLocalCommands()
	}
	registry := &Registry{Commands: make([]*Command, 0, len(commands)), treeBuild: &sync.Once{}, localOnly: !includeAPI, byName: make(map[string]*Command, len(commands)), byPath: make(map[string]*Command, len(commands))}
	for _, cmd := range commands {
		registry.add(cloneStartupCommand(cmd))
	}
	registry.treeSnapshot()
	return registry
}

func cloneStartupCommand(source *Command) *Command {
	clone := *source
	clone.Path = slices.Clone(source.Path)
	clone.CanonicalPath = slices.Clone(source.CanonicalPath)
	clone.Aliases = slices.Clone(source.Aliases)
	clone.AliasPaths = slices.Clone(source.AliasPaths)
	for i, path := range clone.AliasPaths {
		clone.AliasPaths[i] = slices.Clone(path)
	}
	clone.Examples = slices.Clone(source.Examples)
	clone.Security = slices.Clone(source.Security)
	for i, requirement := range source.Security {
		if requirement == nil {
			continue
		}
		clone.Security[i] = make(map[string][]string, len(requirement))
		for scheme, scopes := range requirement {
			clone.Security[i][scheme] = slices.Clone(scopes)
		}
	}
	clone.Arguments = slices.Clone(source.Arguments)
	for i := range clone.Arguments {
		arg := &clone.Arguments[i]
		arg.Enum = slices.Clone(arg.Enum)
		arg.Variants = slices.Clone(arg.Variants)
		arg.RequiredFor = slices.Clone(arg.RequiredFor)
		if arg.Explode != nil {
			value := *arg.Explode
			arg.Explode = &value
		}
	}
	return &clone
}

var catalogMetadata = sync.OnceValue(func() []byte { return apispec.Section("metadata") })

var metadataDocument = sync.OnceValue(func() openAPIDocument {
	var doc openAPIDocument
	if err := json.Unmarshal(catalogMetadata(), &doc); err != nil {
		panic(err)
	}
	return doc
})

func loadOperationMetadata() openAPIDocument {
	if fullSnapshotLoaded.Load() {
		doc, _ := loadOpenAPI()
		return doc
	}
	return metadataDocument()
}
func operationMetadataByID(id string) (openAPIOperation, bool) {
	if fullSnapshotLoaded.Load() {
		return openAPIOperationByID(id)
	}
	op, ok := operationMetadata()[id]
	return op, ok
}

var operationMetadata = sync.OnceValue(func() map[string]openAPIOperation {
	result := map[string]openAPIOperation{}
	for _, methods := range loadOperationMetadata().Paths {
		for _, op := range methods {
			result[op.OperationID] = op
		}
	}
	return result
})

var schemaComponents sync.Map

func schemaComponent(name string) (map[string]any, bool) {
	if fullSnapshotLoaded.Load() {
		doc, _ := loadOpenAPI()
		node, ok := doc.Components.Schemas[name]
		return node, ok
	}
	if node, ok := schemaComponents.Load(name); ok {
		return node.(map[string]any), true
	}
	var node map[string]any
	if !apispec.Schema(name, &node) {
		return nil, false
	}
	actual, _ := schemaComponents.LoadOrStore(name, node)
	return actual.(map[string]any), true
}
func componentReferenceName(ref string) (string, bool) {
	name, ok := strings.CutPrefix(ref, "#/components/schemas/")
	return strings.ReplaceAll(strings.ReplaceAll(name, "~1", "/"), "~0", "~"), ok
}

func resolveComponentReference(ref string) (map[string]any, bool) {
	name, ok := componentReferenceName(ref)
	if !ok {
		return nil, false
	}
	return schemaComponent(name)
}

// Load only the definitions reachable from this command, including discriminator
// mapping targets. Full event/catalog inspection still uses loadOpenAPI.
func commandOpenAPI(cmd *Command, input bool) openAPIDocument {
	var doc openAPIDocument
	if cmd.contract != nil {
		doc.Components.Schemas = cmd.contract.schemas
	} else {
		op, _ := cmd.operation()
		doc.Components.Schemas = commandSchemaGraph(cmd, op, input, !input)
	}
	return doc
}

func commandSchemaGraph(cmd *Command, op openAPIOperation, input, output bool) map[string]map[string]any {
	schemas := map[string]map[string]any{}
	wanted := map[string]bool{}
	if input {
		if cmd.InputSchema != "" {
			wanted[cmd.InputSchema] = true
		}
		_, body := requestContentSchema(op.RequestBody)
		collectComponentRefs(body, wanted)
		for _, parameter := range op.Parameters {
			collectComponentRefs(parameter["schema"], wanted)
		}
	}
	if output {
		if cmd.OutputSchema != "" {
			wanted[cmd.OutputSchema] = true
		}
		for _, response := range op.Responses {
			content, _ := response["content"].(map[string]any)
			for _, raw := range content {
				media, _ := raw.(map[string]any)
				collectComponentRefs(media["schema"], wanted)
			}
		}
	}
	for len(wanted) > 0 {
		var name string
		for name = range wanted {
			break
		}
		delete(wanted, name)
		if _, ok := schemas[name]; ok {
			continue
		}
		node, ok := schemaComponent(name)
		if !ok || node == nil {
			panic("missing catalog component: " + name)
		}
		schemas[name] = node
		collectComponentRefs(node, wanted)
	}
	return schemas
}
