package process

import (
	"context"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	registrationType = "process-tool-registration"
	toolCodeType     = "process-tool-code"
)

// ToolRegistration is the administrator's input to register one tool: its contract and its Python source.
type ToolRegistration struct {
	Tool   Tool   `json:"tool"`
	Source string `json:"source"`
}

// ToolReceipt names every node a registration or retirement allocated or changed and the status it ended in.
type ToolReceipt struct {
	RegistrationID int64  `json:"registrationId,omitempty"`
	CodeID         int64  `json:"codeId,omitempty"`
	CodeSHA256     string `json:"codeSha256,omitempty"`
	Status         string `json:"status,omitempty"`
}

type toolRecord struct {
	Tool Tool   `json:"tool"`
	Code Member `json:"code"`
}

type registeredTool struct {
	toolRecord
	id     int64
	status string
}

type eligibleTool struct {
	registeredTool
	source string
}

type toolRegistry struct {
	records    []registeredTool
	candidates []eligibleTool
}

// DecodeToolRegistration reads one registration from input, refusing invalid UTF-8, unpaired surrogate escapes, duplicate or unknown keys and anything over MaxDefinitionBytes.
func DecodeToolRegistration(input io.Reader) (ToolRegistration, error) {
	var registration ToolRegistration
	data, err := io.ReadAll(io.LimitReader(input, MaxDefinitionBytes+1))
	if err != nil || len(data) > MaxDefinitionBytes || hasLoneSurrogate(string(data)) || decode(string(data), &registration) != nil {
		return ToolRegistration{}, failure("invalid_registration", "registration is not one bounded UTF-8 JSON object of unique known keys without unpaired surrogates")
	}
	return registration, nil
}

func surrogateEscape(data string, i int) (uint64, bool) {
	if i+6 > len(data) || data[i] != '\\' || data[i+1] != 'u' {
		return 0, false
	}
	code, err := strconv.ParseUint(data[i+2:i+6], 16, 32)
	return code, err == nil
}

func hasLoneSurrogate(data string) bool {
	inString := false
	for i := 0; i < len(data); i++ {
		switch {
		case !inString:
			inString = data[i] == '"'
		case data[i] == '"':
			inString = false
		case data[i] == '\\':
			code, ok := surrogateEscape(data, i)
			switch {
			case ok && code >= 0xDC00 && code <= 0xDFFF:
				return true
			case ok && code >= 0xD800 && code < 0xDC00:
				low, paired := surrogateEscape(data, i+6)
				if !paired || low < 0xDC00 || low > 0xDFFF {
					return true
				}
				i += 11
			case ok:
				i += 5
			default:
				i++
			}
		}
	}
	return false
}

func validSource(source string) bool {
	return strings.TrimSpace(source) != "" && utf8.ValidString(source)
}

func plainContract(tool Tool) bool {
	return tool.Builtin == "" && tool.Code == 0 && tool.Memory == nil && tool.GraphRead == nil && tool.GraphWrite == nil
}

func (o *Operator) listable(tool Tool) bool {
	return plainContract(tool) && tool.Version == 2 && pathKey.MatchString(tool.Name) && strings.TrimSpace(tool.Description) != "" && tool.Schema.Type == "object" && tool.Schema.check() == nil && !slices.ContainsFunc(o.Profile.Catalogue, func(base Tool) bool { return base.Name == tool.Name })
}

func (o *Operator) private(n RegistryNode, root int64, kind string) bool {
	return n.RootNodeID == root && n.Access == 0 && n.OwnerID == o.Profile.PrincipalID && n.Type == kind
}

func (o *Operator) registeredTool(n RegistryNode) (registeredTool, bool) {
	var record toolRecord
	if !o.private(n, o.Profile.RegistryRoot, registrationType) || decode(n.Content, &record) != nil || !plainContract(record.Tool) || record.Code.ID <= 0 || len(record.Code.SHA256) != 64 {
		return registeredTool{}, false
	}
	return registeredTool{toolRecord: record, id: n.ID, status: n.Status}, true
}

func (o *Operator) readToolRegistry(ctx context.Context) (toolRegistry, error) {
	unavailable := failure("registry_unavailable", "tool registry unavailable")
	nodes, err := o.Store.ToolRegistrations(ctx, o.Profile.RegistryRoot)
	if err != nil {
		return toolRegistry{}, unavailable
	}
	var registry toolRegistry
	for _, n := range nodes {
		record, ok := o.registeredTool(n)
		if !ok {
			continue
		}
		registry.records = append(registry.records, record)
		if record.status != "active" || !o.listable(record.Tool) {
			continue
		}
		code, found, err := o.Store.OperatorNode(ctx, record.Code.ID)
		if err != nil {
			return toolRegistry{}, unavailable
		}
		if found && o.private(code, o.Profile.RegistryRoot, toolCodeType) && Hash(code.Content) == record.Code.SHA256 && validSource(code.Content) {
			registry.candidates = append(registry.candidates, eligibleTool{registeredTool: record, source: code.Content})
		}
	}
	return registry, nil
}

func (r toolRegistry) carries(name string) bool {
	return slices.ContainsFunc(r.candidates, func(c eligibleTool) bool { return c.Tool.Name == name })
}

func (r toolRegistry) eligible() []eligibleTool {
	eligible := []eligibleTool{}
	for _, c := range r.candidates {
		if !slices.ContainsFunc(r.candidates, func(other eligibleTool) bool { return other.id != c.id && other.Tool.Name == c.Tool.Name }) {
			eligible = append(eligible, c)
		}
	}
	slices.SortFunc(eligible, func(a, b eligibleTool) int { return strings.Compare(a.Tool.Name, b.Tool.Name) })
	return eligible
}

func (r toolRegistry) offered(base []Tool) []Tool {
	for _, c := range r.eligible() {
		base = append(base, c.Tool)
	}
	return base
}

func (r toolRegistry) named(name string) (eligibleTool, bool) {
	for _, c := range r.eligible() {
		if c.Tool.Name == name {
			return c, true
		}
	}
	return eligibleTool{}, false
}

func (r toolRegistry) permits(tool Tool, hash string) bool {
	for _, c := range r.eligible() {
		if c.Code.SHA256 == hash && c.Tool.Name == tool.Name && tool.Version == 2 && schemaNarrows(tool.Schema, c.Tool.Schema) {
			return true
		}
	}
	return false
}

func (r toolRegistry) pins(hash string) bool {
	return slices.ContainsFunc(r.eligible(), func(c eligibleTool) bool { return c.Code.SHA256 == hash })
}

func (r toolRegistry) finallyRetired(hash string) bool {
	pinned := false
	for _, record := range r.records {
		if record.Code.SHA256 == hash {
			if record.status != "retired" {
				return false
			}
			pinned = true
		}
	}
	return pinned
}

func registryOperator(ctx context.Context, store OperatorStore, profile OperatorProfile) (*Operator, error) {
	if profile.Realm != store.OperatorRealm() || profile.PrincipalID <= 0 || profile.RegistryRoot <= 0 {
		return nil, failure("invalid_operator_config", "operator profile is incomplete or in another realm")
	}
	principal, err := store.OperatorPrincipal(ctx)
	if err != nil || principal != profile.PrincipalID {
		return nil, failure("invalid_operator_config", "Graph credential principal does not match profile")
	}
	root, ok, err := store.OperatorNode(ctx, profile.RegistryRoot)
	if err != nil || !ok || root.OwnerID != profile.PrincipalID || root.Access != 0 {
		return nil, failure("invalid_operator_config", "registry root is not privately owned by configured principal")
	}
	return &Operator{Store: store, Profile: profile}, nil
}

// RegisterTool writes one private code node and its active registration record under the registry root, reading each back.
func RegisterTool(ctx context.Context, store OperatorStore, profile OperatorProfile, registration ToolRegistration) (ToolReceipt, error) {
	o, err := registryOperator(ctx, store, profile)
	if err != nil {
		return ToolReceipt{}, err
	}
	name := registration.Tool.Name
	if !o.listable(registration.Tool) || !validSource(registration.Source) {
		return ToolReceipt{}, failure("invalid_registration", "tool contract or source is invalid, or the name belongs to a catalogue tool")
	}
	registry, err := o.readToolRegistry(ctx)
	if err != nil {
		return ToolReceipt{}, err
	}
	if registry.carries(name) {
		return ToolReceipt{}, failure("invalid_registration", "tool name is already registered")
	}
	return o.writeRegistration(ctx, registration, func(ToolReceipt) error { return nil })
}

func (o *Operator) writeRegistration(ctx context.Context, registration ToolRegistration, beforeActivation func(ToolReceipt) error) (ToolReceipt, error) {
	name := registration.Tool.Name
	root := o.Profile.RegistryRoot
	codeID, err := o.Store.CreateTaskNode(ctx, toolCodeType, name, root, 0)
	receipt := ToolReceipt{CodeID: codeID}
	if err != nil {
		return receipt, err
	}
	allocated, err := o.privateNode(ctx, codeID, root, toolCodeType)
	if err != nil || allocated.Name != name || allocated.Content != "" {
		return receipt, failure("registry_unavailable", "code allocation was not confirmed before writes")
	}
	if err = o.Store.SetProcessTextContent(ctx, codeID, registration.Source); err != nil {
		return receipt, err
	}
	written, err := o.privateNode(ctx, codeID, root, toolCodeType)
	if err != nil || written.Content != registration.Source {
		return receipt, failure("registry_unavailable", "code readback failed")
	}
	pin := Member{ID: codeID, SHA256: Hash(registration.Source)}
	receipt.CodeSHA256 = pin.SHA256
	receipt.RegistrationID, err = o.writeRecord(ctx, registrationType, name, root, toolRecord{Tool: registration.Tool, Code: pin}, []int64{codeID})
	if err != nil {
		return receipt, err
	}
	receipt.Status = "unknown"
	if err = beforeActivation(receipt); err != nil {
		return receipt, err
	}
	if err = o.changeRecordStatus(ctx, receipt.RegistrationID, registrationType, "active"); err != nil {
		return receipt, err
	}
	receipt.Status = "active"
	return receipt, nil
}

// RetireTool sets any valid registration record retired, writing nothing when it already is.
func RetireTool(ctx context.Context, store OperatorStore, profile OperatorProfile, id int64) (ToolReceipt, error) {
	o, err := registryOperator(ctx, store, profile)
	if err != nil {
		return ToolReceipt{}, err
	}
	n, found, err := store.OperatorNode(ctx, id)
	if err != nil {
		return ToolReceipt{}, failure("registry_unavailable", "registration read failed")
	}
	record, valid := o.registeredTool(n)
	if !found || !valid {
		return ToolReceipt{}, failure("invalid_registration", "node is not a valid tool registration")
	}
	receipt := ToolReceipt{RegistrationID: id, CodeID: record.Code.ID, CodeSHA256: record.Code.SHA256, Status: "retired"}
	if record.status == "retired" {
		return receipt, nil
	}
	if err = o.changeRecordStatus(ctx, id, registrationType, "retired"); err != nil {
		receipt.Status = "unknown"
		return receipt, err
	}
	return receipt, nil
}
