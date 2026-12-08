package codex

import (
	"bytes"
	"sort"

	"github.com/pelletier/go-toml/v2/unstable"
)

// rewriteMCPServer removes the named registration and its nested settings.
// To restore a displaced server, replacement contains its TOML assignment.
func rewriteMCPServer(body []byte, replacement string) ([]byte, error) {
	newline := lineEnding(body)
	insertion := edit{value: "mcp_servers." + replacement + newline}
	var edits []edit
	var parser unstable.Parser
	parser.Reset(body)
	var table []string
	for parser.NextExpression() {
		n := parser.Expression()
		switch n.Kind {
		case unstable.Table, unstable.ArrayTable:
			table = keys(n)
			if len(table) == 0 || table[0] != "mcp_servers" {
				continue
			}
			if len(table) >= 2 && table[1] == providerID {
				edits = append(edits, removeHeader(body, n))
			} else if len(table) == 1 && replacement != "" {
				key := n.Key()
				key.Next()
				start := int(key.Node().Raw.Offset)
				at := bytes.IndexByte(body[start:], '\n')
				if at < 0 {
					insertion = edit{len(body), len(body), newline + replacement + newline}
				} else {
					at += start + 1
					insertion = edit{at, at, replacement + newline}
				}
			}
		case unstable.KeyValue:
			path := append(append([]string(nil), table...), keys(n)...)
			if len(path) == 0 || path[0] != "mcp_servers" {
				continue
			}
			raw := n.Raw
			if len(path) >= 2 && path[1] == providerID {
				edits = append(edits, removeExpression(body, int(raw.Offset), int(raw.Offset+raw.Length)))
			} else if len(path) == 1 && n.Value().Kind == unstable.InlineTable {
				end := int(raw.Offset+raw.Length) - 1
				edits = append(edits, inlineMCPServerEdits(body[:end], n.Value(), replacement)...)
				replacement = ""
			}
		}
	}
	if parser.Error() != nil {
		return nil, conflict
	}
	if replacement != "" {
		edits = append(edits, insertion)
	}
	sort.Slice(edits, func(i, j int) bool {
		if edits[i].start == edits[j].start {
			return edits[i].end < edits[j].end
		}
		return edits[i].start < edits[j].start
	})
	var result bytes.Buffer
	last := 0
	for _, e := range edits {
		if e.start < last || e.end > len(body) {
			return nil, conflict
		}
		result.Write(body[last:e.start])
		result.WriteString(e.value)
		last = e.end
	}
	result.Write(body[last:])
	return result.Bytes(), nil
}

func inlineMCPServerEdits(body []byte, table *unstable.Node, replacement string) []edit {
	var edits []edit
	keptComma := -1
	it := table.Children()
	for it.Next() {
		item := it.Node()
		if item.Kind != unstable.KeyValue {
			continue
		}
		start, end := int(item.Raw.Offset), int(item.Raw.Offset+item.Raw.Length)
		comma := inlineComma(body, end)
		if keys(item)[0] != providerID {
			keptComma = comma
			continue
		}
		if replacement != "" {
			edits = append(edits, edit{start, end, replacement})
			replacement = ""
			keptComma = comma
			continue
		}
		// Remove a following separator, or the last retained separator when
		// this is the final item and the table has no trailing comma.
		if comma < 0 {
			comma = keptComma
			if comma >= 0 && len(bytes.TrimSpace(body[comma+1:start])) == 0 {
				edits = append(edits, edit{start: comma, end: end})
				continue
			}
		}
		edits = append(edits, edit{start: start, end: end})
		if comma >= 0 {
			edits = append(edits, edit{start: comma, end: comma + 1})
		}
	}
	return edits
}

func inlineComma(body []byte, at int) int {
	for at < len(body) {
		switch body[at] {
		case ',':
			return at
		case ' ', '\t', '\r', '\n':
		case '#':
			end := bytes.IndexByte(body[at:], '\n')
			if end < 0 {
				return -1
			}
			at += end
		default:
			return -1
		}
		at++
	}
	return -1
}
