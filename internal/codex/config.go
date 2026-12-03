// Package codex configures a Codex gateway while preserving the user's existing settings.
package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

const providerID = "keydock-connect"

// Version zero is the original v0.4.14 candidate. Its exact managed fields
// must still be reproducible for conflict checks during upgrade and restore.
const currentMCPConfigVersion = 1

func validInputs(base, model, key string) error {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.ForceQuery || strings.ContainsAny(base, "?#") {
		return errors.New("模型网关必须是无凭据、查询参数和片段的 HTTPS 地址")
	}
	for _, value := range []string{model, key} {
		if !validValue(value) {
			return errors.New("模型或 API Key 为空或包含无效字符")
		}
	}
	return nil
}

func validValue(value string) bool {
	return value != "" && value == strings.TrimSpace(value) && utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) == -1
}

// JSON strings containing normal path/label characters are also TOML basic strings.
func quoted(value string) string {
	data, _ := json.Marshal(value)
	return strings.ReplaceAll(string(data), "\x7f", `\u007f`)
}

const instructionsKey = "developer_instructions"

func lineEnding(data []byte) string {
	if bytes.Contains(data, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

func renderModel(data []byte, model string) ([]byte, error) {
	body := bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})
	start := len(data) - len(body)
	end := start
	literal := quoted(model)
	replacement := "model = " + literal + lineEnding(body)
	var parser unstable.Parser
	parser.Reset(body)
	for parser.NextExpression() {
		n := parser.Expression()
		if n.Kind == unstable.Table || n.Kind == unstable.ArrayTable {
			break
		}
		if n.Kind != unstable.KeyValue {
			continue
		}
		path := keys(n)
		if len(path) != 1 || path[0] != "model" {
			continue
		}
		value := n.Value()
		if value.Kind != unstable.String {
			return nil, invalidModel
		}
		if string(value.Data) == model {
			return data, nil
		}
		start += int(value.Raw.Offset)
		end = start + int(value.Raw.Length)
		replacement = literal
		break
	}
	output := bytes.Join([][]byte{data[:start], []byte(replacement), data[end:]}, nil)
	if _, err := parseSettings(output); err != nil {
		return nil, conflict
	}
	return output, nil
}

type edit struct {
	start, end int
	value      string
}

func inlineSeparator(body []byte, at int, entries map[string]any) string {
	if len(entries) == 0 {
		return ""
	}
	if bytes.HasSuffix(bytes.TrimSpace(body[:at]), []byte(",")) {
		return " "
	}
	return ", "
}

// Encode each additional option as one TOML assignment. Nested tables are
// inline so the same values work in both inline and ordinary registrations.
func extraAssignments(live map[string]any, owned ...string) ([]string, error) {
	var result []string
	for _, key := range slices.Sorted(maps.Keys(live)) {
		if slices.Contains(owned, key) {
			continue
		}
		var encoded bytes.Buffer
		err := toml.NewEncoder(&encoded).SetTablesInline(true).Encode(map[string]any{key: live[key]})
		if err != nil {
			return nil, err
		}
		result = append(result, strings.TrimSuffix(encoded.String(), "\n"))
	}
	return result, nil
}

// Build from the original bytes on each apply so our own tables never accumulate.
// Edit root string literals only; all existing comments and unrelated settings survive.
func (rev *revision) render(original []byte, previous map[string]any) ([]byte, error) {
	if !filepath.IsAbs(rev.Command) {
		return nil, errors.New("凭据助手路径必须为绝对路径")
	}
	bom := []byte{0xef, 0xbb, 0xbf}
	body := bytes.TrimPrefix(original, bom)
	var existing map[string]any
	if err := toml.Unmarshal(body, &existing); err != nil {
		return nil, errors.New("现有 Codex 配置不是有效的 TOML")
	}
	if value, found := existing["model_providers"]; found {
		providers, ok := value.(map[string]any)
		if !ok {
			return nil, errors.New("现有 model_providers 配置类型无效")
		}
		if _, found := providers[providerID]; found {
			return nil, errors.New("现有配置已使用 keydock-connect 提供商名称")
		}
	}
	if value, found := existing["mcp_servers"]; found {
		servers, ok := value.(map[string]any)
		if !ok {
			return nil, errors.New("现有 mcp_servers 配置类型无效")
		}
		if _, found := servers[providerID]; found {
			return nil, errors.New("现有配置已使用 keydock-connect MCP 服务名称")
		}
	}
	target := map[string]string{"model": rev.Model, "model_provider": providerID}
	var p unstable.Parser
	p.Reset(body)
	var edits []edit
	inlineProvidersAt := -1
	inlineMCPAt := -1
	for p.NextExpression() {
		n := p.Expression()
		if n.Kind == unstable.Table || n.Kind == unstable.ArrayTable {
			break // following key-values belong to a table
		}
		if n.Kind != unstable.KeyValue {
			continue
		}
		names := n.Key()
		names.Next()
		name := string(names.Node().Data)
		if names.Next() {
			continue
		}
		if name == "model_providers" && n.Value().Kind == unstable.InlineTable {
			inlineProvidersAt = int(n.Raw.Offset+n.Raw.Length) - 1
		}
		if name == "mcp_servers" && n.Value().Kind == unstable.InlineTable {
			inlineMCPAt = int(n.Raw.Offset+n.Raw.Length) - 1
		}
		if value, present := target[name]; present {
			if n.Value().Kind != unstable.String {
				return nil, errors.New("现有 model 或 model_provider 配置类型无效")
			}
			r := n.Value().Raw
			edits = append(edits, edit{int(r.Offset), int(r.Offset + r.Length), quoted(value)})
			delete(target, name)
		}
	}
	newline := lineEnding(body)
	var prefix strings.Builder
	for _, name := range []string{"model", "model_provider"} {
		if value, present := target[name]; present {
			prefix.WriteString(name + " = " + quoted(value) + newline)
		}
	}
	pairs := []string{"name = \"KeyDock\"", "base_url = " + quoted(rev.BaseURL), "wire_api = \"responses\""}
	auth := []string{"command = " + quoted(rev.Command), "args = [\"--credential\"]"}
	mcpFields := []string{"command = " + quoted(rev.Command), `args = ["--mcp"]`}
	if rev.MCPConfigVersion == 0 {
		mcpFields = append(mcpFields, `env_vars = ["CODEX_HOME"]`)
	} else {
		// Allow the five-minute gateway request to finish and report an error
		// or publish the result before Codex times out the tool.
		mcpFields = append(mcpFields, `env_vars = ["CODEX_HOME", "KEYDOCK_IMAGE_WORKSPACE"]`, "tool_timeout_sec = 360")
	}
	// When replacing an existing registration, carry forward data outside its
	// managed keys, including fields introduced by future Codex versions.
	provider := providerValues(previous)
	providerExtras, err := extraAssignments(provider, "name", "base_url", "wire_api", "auth")
	if err != nil {
		return nil, err
	}
	pairs = append(pairs, providerExtras...)
	previousAuth, _ := provider["auth"].(map[string]any)
	authExtras, err := extraAssignments(previousAuth, "command", "args")
	if err != nil {
		return nil, err
	}
	auth = append(auth, authExtras...)
	mcpExtras, err := extraAssignments(mcpValues(previous), "command", "args", "env_vars", "tool_timeout_sec")
	if err != nil {
		return nil, err
	}
	mcpFields = append(mcpFields, mcpExtras...)

	var suffix strings.Builder
	if inlineProvidersAt >= 0 {
		// An inline table is sealed in TOML and cannot be extended using a table header.
		separator := inlineSeparator(body, inlineProvidersAt, existing["model_providers"].(map[string]any))
		fields := append(pairs, "auth = { "+strings.Join(auth, ", ")+" }")
		edits = append(edits, edit{inlineProvidersAt, inlineProvidersAt, separator + providerID + " = { " + strings.Join(fields, ", ") + " }"})
	} else {
		header := "model_providers." + providerID
		suffix.WriteString(newline + "[" + header + "]" + newline + strings.Join(pairs, newline) + newline + "[" + header + ".auth]" + newline + strings.Join(auth, newline) + newline)
	}
	if inlineMCPAt >= 0 {
		separator := inlineSeparator(body, inlineMCPAt, existing["mcp_servers"].(map[string]any))
		edits = append(edits, edit{inlineMCPAt, inlineMCPAt, separator + providerID + " = { " + strings.Join(mcpFields, ", ") + " }"})
	} else {
		header := "mcp_servers." + providerID
		suffix.WriteString(newline + "[" + header + "]" + newline + strings.Join(mcpFields, newline) + newline)
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var out bytes.Buffer
	if len(body) != len(original) {
		out.Write(bom)
	}
	out.WriteString(prefix.String())
	last := 0
	for _, e := range edits {
		out.Write(body[last:e.start])
		out.WriteString(e.value)
		last = e.end
	}
	out.Write(body[last:])
	out.WriteString(suffix.String())
	if err := toml.Unmarshal(bytes.TrimPrefix(out.Bytes(), bom), &map[string]any{}); err != nil {
		return nil, errors.New("无法安全合并此 Codex 配置")
	}
	rev.MCP = true
	rev.ImageInstructions = ""
	return out.Bytes(), nil
}
