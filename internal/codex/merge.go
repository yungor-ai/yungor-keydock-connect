package codex

import (
	"bytes"
	"maps"
	"math"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

func parseSettings(data []byte) (map[string]any, error) {
	doc := map[string]any{}
	err := toml.Unmarshal(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}), &doc)
	return doc, err
}

func providerValues(doc map[string]any) map[string]any {
	providers, _ := doc["model_providers"].(map[string]any)
	provider, _ := providers[providerID].(map[string]any)
	return provider
}

func mcpValues(doc map[string]any) map[string]any {
	servers, _ := doc["mcp_servers"].(map[string]any)
	server, _ := servers[providerID].(map[string]any)
	return server
}

// TOML values may include NaN, which differs from itself under reflect.DeepEqual.
func sameTOMLValue(before, after any) bool {
	switch a := before.(type) {
	case map[string]any:
		b, ok := after.(map[string]any)
		return ok && maps.EqualFunc(a, b, sameTOMLValue)
	case []any:
		b, ok := after.([]any)
		return ok && slices.EqualFunc(a, b, sameTOMLValue)
	case float64:
		b, ok := after.(float64)
		return ok && (a == b || math.IsNaN(a) && math.IsNaN(b))
	default:
		return reflect.DeepEqual(before, after)
	}
}

// Compare only the keys Connect wrote. Other settings belong to Codex or the user.
func matchesFields(live, owned map[string]any) bool {
	for key, expected := range owned {
		value := live[key]
		if table, ok := expected.(map[string]any); ok {
			actual, ok := value.(map[string]any)
			if !ok || !matchesFields(actual, table) {
				return false
			}
			continue
		}
		// Codex may store a duration as 360.0 instead of 360.
		if seconds, ok := expected.(int64); ok && key == "tool_timeout_sec" {
			if duration, ok := value.(float64); ok && duration == float64(seconds) {
				continue
			}
		}
		if !reflect.DeepEqual(value, expected) {
			return false
		}
	}
	return true
}

func keys(n *unstable.Node) []string {
	var result []string
	it := n.Key()
	for it.Next() {
		result = append(result, string(it.Node().Data))
	}
	return result
}

func rootLiterals(doc []byte) map[string]string {
	result := map[string]string{}
	var p unstable.Parser
	p.Reset(bytes.TrimPrefix(doc, []byte{0xef, 0xbb, 0xbf}))
	for p.NextExpression() {
		n := p.Expression()
		if n.Kind == unstable.Table || n.Kind == unstable.ArrayTable {
			break
		}
		if n.Kind != unstable.KeyValue {
			continue
		}
		names := keys(n)
		if len(names) == 1 && (names[0] == "model" || names[0] == "model_provider" || names[0] == instructionsKey) {
			result[names[0]] = string(p.Raw(n.Value().Raw))
		}
	}
	return result
}

// Remove the expression and its line ending if the rest of the line is blank.
// A trailing comment is retained as its own comment.
func removeExpression(data []byte, start, end int) edit {
	lineStart := bytes.LastIndexByte(data[:start], '\n') + 1
	if len(bytes.TrimSpace(data[lineStart:start])) == 0 {
		start = lineStart
	}
	offset := bytes.IndexByte(data[end:], '\n')
	lineEnd := len(data)
	if offset >= 0 {
		lineEnd = end + offset + 1
	}
	if len(bytes.TrimSpace(data[end:lineEnd])) == 0 {
		end = lineEnd
	}
	return edit{start: start, end: end}
}

func removeHeader(body []byte, n *unstable.Node) edit {
	it := n.Key()
	it.Next()
	first := int(it.Node().Raw.Offset)
	last := it.Node().Raw
	for it.Next() {
		last = it.Node().Raw
	}
	start := bytes.LastIndexByte(body[:first], '\n') + 1
	end := int(last.Offset + last.Length)
	for end < len(body) && (body[end] == ' ' || body[end] == '\t' || body[end] == ']') {
		end++
	}
	return removeExpression(body, start, end)
}

func inlineProviderEdit(body []byte, n *unstable.Node) (edit, bool) {
	it := n.Children()
	for it.Next() {
		item := it.Node()
		if item.Kind != unstable.KeyValue {
			continue
		}
		k := keys(item)
		if len(k) != 1 || k[0] != providerID {
			continue
		}
		start, end := int(item.Raw.Offset), int(item.Raw.Offset+item.Raw.Length)
		// Prefer removing the immediately preceding separator so an existing
		// trailing comma and neighbouring entries retain their spelling.
		before := start
		for before > 0 && (body[before-1] == ' ' || body[before-1] == '\t' || body[before-1] == '\r' || body[before-1] == '\n') {
			before--
		}
		if before > 0 && body[before-1] == ',' {
			return edit{start: before - 1, end: end}, true
		}
		after := end
		for after < len(body) && (body[after] == ' ' || body[after] == '\t' || body[after] == '\r' || body[after] == '\n') {
			after++
		}
		if after < len(body) && body[after] == ',' {
			end = after + 1
		}
		return edit{start: start, end: end}, true
	}
	return edit{}, false
}

func (s *state) managedSettings(current snapshot) (map[string]any, error) {
	if s.Active == nil || !current.Present {
		return nil, conflict
	}
	live, err := parseSettings(current.Data)
	if err != nil {
		return nil, conflict
	}
	if current.digest() == s.Active.Digest {
		return live, nil
	}
	rev := *s.Active
	installed, err := rev.render(nil, nil)
	if err != nil {
		return nil, conflict
	}
	ours, err := parseSettings(installed)
	if err != nil || live["model_provider"] != ours["model_provider"] || !matchesFields(providerValues(live), providerValues(ours)) {
		return nil, conflict
	}
	if s.Active.MCP && !matchesFields(mcpValues(live), mcpValues(ours)) {
		return nil, conflict
	}
	return live, nil
}

// Restore the original provider and model while preserving edits to other settings.
// Codex can change the model selection without changing the managed provider.
func (s *state) unconfigured(current snapshot) (snapshot, error) {
	if current.digest() == s.expected() {
		return s.Original, nil
	}
	live, err := s.managedSettings(current)
	if err != nil {
		return snapshot{}, err
	}
	original, err := parseSettings(s.Original.Data)
	if err != nil {
		return snapshot{}, conflict
	}
	originalValues := rootLiterals(s.Original.Data)
	bom := []byte{0xef, 0xbb, 0xbf}
	body := bytes.TrimPrefix(current.Data, bom)
	hasBOM := len(body) != len(current.Data)
	originalServers, _ := original["mcp_servers"].(map[string]any)
	displacedServer, restoreDisplacedServer := originalServers[providerID]
	if s.Active.MCP {
		var replacement string
		if restoreDisplacedServer {
			var encoded bytes.Buffer
			if err := toml.NewEncoder(&encoded).SetTablesInline(true).Encode(map[string]any{providerID: displacedServer}); err != nil {
				return snapshot{}, conflict
			}
			replacement = strings.TrimSuffix(encoded.String(), "\n")
		}
		body, err = rewriteMCPServer(body, replacement)
		if err != nil {
			return snapshot{}, err
		}
	}
	var edits []edit
	var p unstable.Parser
	p.Reset(body)
	var table []string
	for p.NextExpression() {
		n := p.Expression()
		switch n.Kind {
		case unstable.Table, unstable.ArrayTable:
			table = keys(n)
			if len(table) >= 2 && table[0] == "model_providers" && table[1] == providerID {
				edits = append(edits, removeHeader(body, n))
			}
		case unstable.KeyValue:
			path := append(append([]string(nil), table...), keys(n)...)
			expr := n.Raw
			if len(path) == 1 && path[0] == instructionsKey && s.Active.ImageInstructions != "" {
				value, ok := live[instructionsKey].(string)
				if !ok {
					continue
				}
				before, after, found := strings.Cut(value, s.Active.ImageInstructions)
				if !found {
					// The user can change the surrounding whitespace or remove
					// our entire instruction while editing their own text.
					before, after, found = strings.Cut(value, strings.TrimPrefix(s.Active.ImageInstructions, "\n\n"))
				}
				if !found {
					continue
				}
				remaining := before + after
				if _, had := original[instructionsKey]; !had && remaining == "" {
					edits = append(edits, removeExpression(body, int(expr.Offset), int(expr.Offset+expr.Length)))
					delete(live, instructionsKey)
				} else {
					replacement := quoted(remaining)
					if remaining == original[instructionsKey] {
						replacement = originalValues[instructionsKey]
					}
					r := n.Value().Raw
					edits = append(edits, edit{int(r.Offset), int(r.Offset + r.Length), replacement})
					live[instructionsKey] = remaining
				}
			} else if len(path) == 1 && (path[0] == "model" || path[0] == "model_provider") {
				if raw, ok := originalValues[path[0]]; ok {
					r := n.Value().Raw
					edits = append(edits, edit{int(r.Offset), int(r.Offset + r.Length), raw})
				} else {
					edits = append(edits, removeExpression(body, int(expr.Offset), int(expr.Offset+expr.Length)))
				}
			} else if len(path) >= 2 && path[0] == "model_providers" && path[1] == providerID {
				edits = append(edits, removeExpression(body, int(expr.Offset), int(expr.Offset+expr.Length)))
			} else if len(path) == 1 && path[0] == "model_providers" && n.Value().Kind == unstable.InlineTable {
				e, ok := inlineProviderEdit(body, n.Value())
				if !ok {
					return snapshot{}, conflict
				}
				edits = append(edits, e)
			}
		}
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var output bytes.Buffer
	if hasBOM {
		output.Write(bom)
	}
	if raw, hadModel := originalValues["model"]; hadModel && live["model"] == nil {
		output.WriteString("model = " + raw + lineEnding(body))
	}
	last := 0
	for _, e := range edits {
		if e.start < last || e.end > len(body) {
			return snapshot{}, conflict
		}
		output.Write(body[last:e.start])
		output.WriteString(e.value)
		last = e.end
	}
	output.Write(body[last:])
	result := output.Bytes()
	// Check every unchanged setting semantically before writing a merged config.
	for _, name := range []string{"model", "model_provider"} {
		if v, ok := original[name]; ok {
			live[name] = v
		} else {
			delete(live, name)
		}
	}
	providers, _ := live["model_providers"].(map[string]any)
	delete(providers, providerID)
	var servers map[string]any
	if s.Active.MCP {
		servers, _ = live["mcp_servers"].(map[string]any)
		if restoreDisplacedServer {
			servers[providerID] = displacedServer
		} else {
			delete(servers, providerID)
		}
	}
	back, err := parseSettings(result)
	if err != nil {
		return snapshot{}, conflict
	}
	if len(providers) == 0 {
		if _, present := back["model_providers"]; !present {
			delete(live, "model_providers")
		}
	}
	if s.Active.MCP && len(servers) == 0 {
		if _, present := back["mcp_servers"]; !present {
			delete(live, "mcp_servers")
		}
	}
	if !sameTOMLValue(live, back) {
		return snapshot{}, conflict
	}
	if !s.Original.Present && len(bytes.TrimSpace(bytes.TrimPrefix(result, bom))) == 0 {
		return snapshot{}, nil
	}
	return snapshot{true, result, current.Mode}, nil
}

// sanitizeForKeyDock strips any existing KeyDock provider/MCP block and invalid
// managed fields from a modified config.toml while preserving all unrelated
// user settings and comments. It returns false if the file cannot be safely
// parsed or cleaned as TOML.
func sanitizeForKeyDock(current snapshot, s *state) (snapshot, bool) {
	return sanitizeKeyDockFields(current, s, true)
}

// Login reset only removes MCP registrations identified as Connect's own.
// Reconnecting still replaces a same-name registration to install its server.
func sanitizeKeyDockFields(current snapshot, s *state, removeMCP bool) (snapshot, bool) {
	if !current.Present {
		return snapshot{}, true
	}
	live, err := parseSettings(current.Data)
	if err != nil {
		return snapshot{}, false
	}
	var original map[string]any
	var originalValues map[string]string
	if s != nil && s.Original.Present {
		if parsed, err := parseSettings(s.Original.Data); err == nil {
			original = parsed
			originalValues = rootLiterals(s.Original.Data)
		}
	}
	isKeyDockProvider := live["model_provider"] == providerID
	bom := []byte{0xef, 0xbb, 0xbf}
	body := bytes.TrimPrefix(current.Data, bom)
	hasBOM := len(body) != len(current.Data)
	if removeMCP && mcpValues(live) != nil {
		cleaned, err := rewriteMCPServer(body, "")
		if err != nil {
			return snapshot{}, false
		}
		body = cleaned
	}
	var edits []edit
	var p unstable.Parser
	p.Reset(body)
	var table []string
	for p.NextExpression() {
		n := p.Expression()
		switch n.Kind {
		case unstable.Table, unstable.ArrayTable:
			table = keys(n)
			if len(table) >= 2 && table[0] == "model_providers" && table[1] == providerID {
				edits = append(edits, removeHeader(body, n))
			}
		case unstable.KeyValue:
			path := append(append([]string(nil), table...), keys(n)...)
			expr := n.Raw
			if len(path) == 1 && path[0] == instructionsKey {
				if n.Value().Kind != unstable.String {
					edits = append(edits, removeExpression(body, int(expr.Offset), int(expr.Offset+expr.Length)))
					continue
				}
				if s == nil || s.Active == nil || s.Active.ImageInstructions == "" {
					continue
				}
				value, ok := live[instructionsKey].(string)
				if !ok {
					continue
				}
				before, after, found := strings.Cut(value, s.Active.ImageInstructions)
				if !found {
					before, after, found = strings.Cut(value, strings.TrimPrefix(s.Active.ImageInstructions, "\n\n"))
				}
				if !found {
					continue
				}
				remaining := before + after
				if _, had := original[instructionsKey]; !had && remaining == "" {
					edits = append(edits, removeExpression(body, int(expr.Offset), int(expr.Offset+expr.Length)))
				} else {
					replacement := quoted(remaining)
					if original != nil && remaining == original[instructionsKey] {
						replacement = originalValues[instructionsKey]
					}
					r := n.Value().Raw
					edits = append(edits, edit{int(r.Offset), int(r.Offset + r.Length), replacement})
				}
			} else if len(path) == 1 && (path[0] == "model" || path[0] == "model_provider") {
				if n.Value().Kind != unstable.String {
					edits = append(edits, removeExpression(body, int(expr.Offset), int(expr.Offset+expr.Length)))
					continue
				}
				if !isKeyDockProvider {
					continue
				}
				if raw, ok := originalValues[path[0]]; ok && (path[0] != "model_provider" || original["model_provider"] != providerID) {
					r := n.Value().Raw
					edits = append(edits, edit{int(r.Offset), int(r.Offset + r.Length), raw})
				} else {
					edits = append(edits, removeExpression(body, int(expr.Offset), int(expr.Offset+expr.Length)))
				}
			} else if len(path) >= 2 && path[0] == "model_providers" && path[1] == providerID {
				edits = append(edits, removeExpression(body, int(expr.Offset), int(expr.Offset+expr.Length)))
			} else if len(path) == 1 && path[0] == "model_providers" {
				if n.Value().Kind == unstable.InlineTable {
					if e, ok := inlineProviderEdit(body, n.Value()); ok {
						edits = append(edits, e)
					}
				} else if _, ok := live["model_providers"].(map[string]any); !ok {
					edits = append(edits, removeExpression(body, int(expr.Offset), int(expr.Offset+expr.Length)))
				}
			} else if removeMCP && len(path) == 1 && path[0] == "mcp_servers" {
				if _, ok := live["mcp_servers"].(map[string]any); !ok {
					edits = append(edits, removeExpression(body, int(expr.Offset), int(expr.Offset+expr.Length)))
				}
			}
		}
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var output bytes.Buffer
	if hasBOM {
		output.Write(bom)
	}
	if isKeyDockProvider {
		if raw, hadModel := originalValues["model"]; hadModel && live["model"] == nil {
			output.WriteString("model = " + raw + lineEnding(body))
		}
	}
	last := 0
	for _, e := range edits {
		if e.start < last || e.end > len(body) {
			return snapshot{}, false
		}
		output.Write(body[last:e.start])
		output.WriteString(e.value)
		last = e.end
	}
	output.Write(body[last:])
	result := output.Bytes()
	parsed, err := parseSettings(result)
	if err != nil || providerValues(parsed) != nil || (removeMCP && mcpValues(parsed) != nil) {
		return snapshot{}, false
	}
	if (s == nil || !s.Original.Present) && len(bytes.TrimSpace(bytes.TrimPrefix(result, bom))) == 0 {
		return snapshot{}, true
	}
	return snapshot{true, result, current.Mode}, true
}

func (rev *revision) recover(s *state, current snapshot) (snapshot, []byte, error) {
	rev.ImageInstructions = ""
	rev.MCP = false
	rev.MCPConfigVersion = currentMCPConfigVersion
	if baseline, ok := sanitizeForKeyDock(current, s); ok {
		if data, err := rev.render(baseline.Data, nil); err == nil {
			return baseline, data, nil
		}
	}
	rev.ImageInstructions = ""
	rev.MCP = false
	rev.MCPConfigVersion = currentMCPConfigVersion
	data, err := rev.render(nil, nil)
	if err != nil {
		return snapshot{}, nil, err
	}
	var baseline snapshot
	if s != nil && s.Active != nil && s.Original.Present {
		if _, parseErr := parseSettings(s.Original.Data); parseErr == nil {
			baseline = s.Original
		}
	}
	return baseline, data, nil
}
