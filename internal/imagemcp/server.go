// Package imagemcp exposes KeyDock image generation and editing over MCP stdio.
// It runs directly in the host user session without shell sandboxes, prompt
// injection, or external Python runtimes.
package imagemcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

const (
	maxRPCFrameBytes   = 16 << 20
	maxInlineImageSize = 8 << 20
	defaultProtocol    = "2025-03-26"
)

// ProfileFunc resolves the currently active gateway URL and API credential.
type ProfileFunc func() (baseURL, apiKey string, err error)

// Server handles MCP JSON-RPC 2.0 requests over stdio.
type Server struct {
	Profile ProfileFunc
	HTTP    *http.Client
	Version string
}

// Serve runs the MCP stdio loop until EOF or context cancellation.
func Serve(ctx context.Context, in io.Reader, out io.Writer, version string, profile ProfileFunc) error {
	s := Server{Profile: profile, Version: version}
	return s.Run(ctx, in, out)
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Run processes newline-delimited JSON-RPC 2.0 messages.
func (s Server) Run(ctx context.Context, in io.Reader, out io.Writer) error {
	reader := bufio.NewReaderSize(in, 64*1024)
	var writeMu sync.Mutex
	send := func(resp rpcResponse) error {
		resp.JSONRPC = "2.0"
		if len(resp.ID) == 0 {
			resp.ID = json.RawMessage("null")
		}
		encoded, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		encoded = append(encoded, '\n')
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = out.Write(encoded)
		return err
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line, err := readFrame(reader, maxRPCFrameBytes)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			if err := send(rpcResponse{Error: &rpcError{Code: -32700, Message: "Parse error"}}); err != nil {
				return err
			}
			continue
		}
		// JSON-RPC notifications omit the "id" member and must not receive a reply.
		if len(req.ID) == 0 {
			continue
		}
		if req.JSONRPC != "2.0" || req.Method == "" {
			if err := send(rpcResponse{ID: req.ID, Error: &rpcError{Code: -32600, Message: "Invalid Request"}}); err != nil {
				return err
			}
			continue
		}
		result, rpcErr := s.dispatch(ctx, req.Method, req.Params)
		if err := send(rpcResponse{ID: req.ID, Result: result, Error: rpcErr}); err != nil {
			return err
		}
	}
}

func readFrame(r *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 {
			if len(buf)+len(frag) > limit {
				return nil, errors.New("MCP 消息超过大小限制")
			}
			buf = append(buf, frag...)
		}
		if err != nil {
			if errors.Is(err, io.EOF) && len(buf) > 0 {
				return buf, nil
			}
			return nil, err
		}
		if !isPrefix {
			return buf, nil
		}
	}
}

func negotiateProtocol(requested string) string {
	switch requested {
	case "2024-11-05", "2025-03-26", "2025-06-18":
		return requested
	default:
		return defaultProtocol
	}
}

func (s Server) dispatch(ctx context.Context, method string, rawParams json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(rawParams) > 0 && !bytes.Equal(rawParams, []byte("null")) {
			if err := json.Unmarshal(rawParams, &params); err != nil {
				return nil, &rpcError{Code: -32602, Message: "Invalid initialize parameters"}
			}
		}
		version := s.Version
		if version == "" {
			version = "0.0.0"
		}
		return map[string]any{
			"protocolVersion": negotiateProtocol(params.ProtocolVersion),
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    "keydock-connect",
				"version": version,
			},
		}, nil

	case "ping":
		return map[string]any{}, nil

	case "tools/list":
		return map[string]any{
			"tools": toolDefinitions(),
		}, nil

	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(rawParams, &call); err != nil || call.Name == "" {
			return nil, &rpcError{Code: -32602, Message: "Invalid tool call parameters"}
		}
		if call.Name != "generate_image" && call.Name != "edit_image" {
			return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("Unknown tool %q", call.Name)}
		}
		return s.callImageTool(ctx, call.Name, call.Arguments), nil

	default:
		return nil, &rpcError{Code: -32601, Message: "Method not found"}
	}
}

func (s Server) callImageTool(ctx context.Context, name string, rawArgs json.RawMessage) map[string]any {
	if s.Profile == nil {
		return toolError("尚未配置 KeyDock 生图凭据", "")
	}
	base, key, err := s.Profile()
	if err != nil {
		return toolError(err.Error(), key)
	}
	if len(rawArgs) == 0 || bytes.Equal(rawArgs, []byte("null")) {
		rawArgs = []byte("{}")
	}

	var out imageResult
	switch name {
	case "generate_image":
		var args generateArgs
		dec := json.NewDecoder(bytes.NewReader(rawArgs))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&args); err != nil {
			return toolError("generate_image 参数无效: "+err.Error(), key)
		}
		out, err = s.generateImage(ctx, base, key, args)
	case "edit_image":
		var args editArgs
		dec := json.NewDecoder(bytes.NewReader(rawArgs))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&args); err != nil {
			return toolError("edit_image 参数无效: "+err.Error(), key)
		}
		out, err = s.editImage(ctx, base, key, args)
	}
	if err != nil {
		return toolError(err.Error(), key)
	}

	summary := fmt.Sprintf("Saved image to %s (%s, %d bytes).", out.Path, out.MIMEType, len(out.Data))
	if out.RevisedPrompt != "" {
		summary += "\nRevised prompt: " + out.RevisedPrompt
	}
	content := []map[string]any{
		{"type": "text", "text": redact(summary, key)},
	}
	if len(out.Data) > 0 && len(out.Data) <= maxInlineImageSize {
		content = append(content, map[string]any{
			"type":     "image",
			"data":     base64.StdEncoding.EncodeToString(out.Data),
			"mimeType": out.MIMEType,
		})
	}
	return map[string]any{
		"content": content,
	}
}

func toolError(message, secret string) map[string]any {
	return map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": redact(message, secret)},
		},
		"isError": true,
	}
}

func redact(text, secret string) string {
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[redacted]")
}

func toolDefinitions() []map[string]any {
	commonOptional := map[string]any{
		"model": map[string]any{
			"type":        "string",
			"description": "Optional image model ID. Defaults to gpt-image-2.",
		},
		"size": map[string]any{
			"type":        "string",
			"description": "Optional image dimensions such as auto, 1024x1024, 1536x1024, or 1024x1536.",
		},
		"quality": map[string]any{
			"type":        "string",
			"enum":        []string{"auto", "low", "medium", "high"},
			"description": "Optional rendering quality.",
		},
		"background": map[string]any{
			"type":        "string",
			"enum":        []string{"auto", "opaque", "transparent"},
			"description": "Optional background transparency mode.",
		},
		"output_format": map[string]any{
			"type":        "string",
			"enum":        []string{"png", "jpeg", "webp"},
			"description": "Optional file format. Inferred from output_path extension when omitted.",
		},
	}

	genProps := map[string]any{
		"prompt": map[string]any{
			"type":        "string",
			"description": "Detailed visual description of the image to generate.",
		},
		"output_path": map[string]any{
			"type":        "string",
			"description": "Destination file path to save the generated image (relative to workspace or absolute).",
		},
	}
	editProps := map[string]any{
		"image_paths": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"minItems":    1,
			"maxItems":    5,
			"description": "Local file paths of 1 to 5 source images (PNG, JPEG, or WebP) to edit or composite.",
		},
		"mask_path": map[string]any{
			"type":        "string",
			"description": "Optional PNG mask file path where transparent pixels mark areas to edit.",
		},
		"prompt": map[string]any{
			"type":        "string",
			"description": "Instructions describing what to modify and what to preserve.",
		},
		"output_path": map[string]any{
			"type":        "string",
			"description": "Destination file path to save the edited image (relative to workspace or absolute).",
		},
	}
	for k, v := range commonOptional {
		genProps[k] = v
		editProps[k] = v
	}

	return []map[string]any{
		{
			"name":        "generate_image",
			"description": "Generate a raster image through the active KeyDock model gateway and save it to output_path.",
			"inputSchema": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"prompt", "output_path"},
				"properties":           genProps,
			},
		},
		{
			"name":        "edit_image",
			"description": "Edit or transform one or more local images through the active KeyDock model gateway and save the result to output_path.",
			"inputSchema": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"image_paths", "prompt", "output_path"},
				"properties":           editProps,
			},
		},
	}
}
