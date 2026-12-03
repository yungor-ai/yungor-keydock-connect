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

const maxActiveImageCalls = 2

type imageCallKey struct{}

type imageCall struct {
	publishMu sync.Mutex
	stop      context.CancelFunc
	cancelled bool // accessed only by the stdio loop
}

func (c *imageCall) cancel() {
	c.publishMu.Lock()
	defer c.publishMu.Unlock()
	c.cancelled = true
	c.stop()
}

// commitImage orders the final filesystem publication against MCP cancellation.
// Staging and validating image bytes take place outside this critical section.
func commitImage(ctx context.Context, publish func() error) error {
	if call, ok := ctx.Value(imageCallKey{}).(*imageCall); ok {
		call.publishMu.Lock()
		defer call.publishMu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return publish()
}

func requestKey(id json.RawMessage) string {
	var value string
	if len(id) > 0 && id[0] == '"' && json.Unmarshal(id, &value) == nil {
		return "s:" + value
	}
	return string(id)
}

type rpcFrame struct {
	data []byte
	err  error
}

func readRPCFrames(ctx context.Context, in io.Reader, frames chan<- rpcFrame) {
	reader := bufio.NewReaderSize(in, 64*1024)
	for {
		data, err := readFrame(reader, maxRPCFrameBytes)
		select {
		case frames <- rpcFrame{data, err}:
		case <-ctx.Done():
			return
		}
		if err != nil {
			return
		}
	}
}

// Run processes newline-delimited JSON-RPC 2.0 messages. Only the session
// loop writes responses. A bounded number of tool workers keep stdin
// available for cancellation and pings during long gateway requests.
func (s Server) Run(ctx context.Context, in io.Reader, out io.Writer) error {
	session, closeSession := context.WithCancel(ctx)
	frames := make(chan rpcFrame)
	go readRPCFrames(session, in, frames)
	active := make(map[string]*imageCall)
	completed := make(chan rpcResponse, maxActiveImageCalls)
	var workers sync.WaitGroup
	defer func() {
		for _, call := range active {
			call.cancel()
		}
		closeSession()
		if closer, ok := in.(io.Closer); ok {
			// A silent peer can leave the frame reader blocked on session shutdown.
			_ = closer.Close()
		}
		workers.Wait()
	}()

	encoder := json.NewEncoder(out)
	send := func(resp rpcResponse) error {
		resp.JSONRPC = "2.0"
		if len(resp.ID) == 0 {
			resp.ID = json.RawMessage("null")
		}
		return encoder.Encode(resp)
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case resp := <-completed:
			key := requestKey(resp.ID)
			call := active[key]
			delete(active, key)
			call.stop()
			if !call.cancelled {
				if err := send(resp); err != nil {
					return err
				}
			}
		case frame := <-frames:
			if errors.Is(frame.err, io.EOF) {
				return nil
			}
			if frame.err != nil {
				return frame.err
			}
			line := bytes.TrimSpace(frame.data)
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
			if len(req.ID) == 0 {
				if req.JSONRPC == "2.0" && req.Method == "notifications/cancelled" {
					var params struct {
						RequestID json.RawMessage `json:"requestId"`
					}
					if json.Unmarshal(req.Params, &params) == nil {
						if call := active[requestKey(params.RequestID)]; call != nil {
							call.cancel()
						}
					}
				}
				continue
			}
			key := requestKey(req.ID)
			resp := rpcResponse{ID: req.ID}
			switch {
			case req.JSONRPC != "2.0" || req.Method == "" || active[key] != nil:
				resp.Error = &rpcError{Code: -32600, Message: "Invalid or duplicate request"}
			case req.Method != "tools/call":
				resp.Result, resp.Error = s.dispatch(session, req.Method, req.Params)
			case len(active) >= maxActiveImageCalls:
				resp.Result = toolError("正在处理其他生图任务，请稍后重试", "")
			default:
				callCtx, stop := context.WithTimeout(session, imageRequestTimeout)
				call := &imageCall{stop: stop}
				active[key] = call
				callCtx = context.WithValue(callCtx, imageCallKey{}, call)
				workers.Go(func() {
					resp.Result, resp.Error = s.dispatch(callCtx, req.Method, req.Params)
					completed <- resp
				})
				continue
			}
			if err := send(resp); err != nil {
				return err
			}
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
			"description": "New file in the authorized KeyDock image directory. Use a relative name or an absolute path inside that directory. Existing files are preserved.",
		},
	}
	editProps := map[string]any{
		"image_paths": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"minItems":    1,
			"maxItems":    5,
			"description": "Paths of 1 to 5 source images (PNG, JPEG, or WebP) within the configured KeyDock image directory.",
		},
		"mask_path": map[string]any{
			"type":        "string",
			"description": "Optional PNG mask within the configured KeyDock image directory. Transparent pixels mark areas to edit.",
		},
		"prompt": map[string]any{
			"type":        "string",
			"description": "Instructions describing what to modify and what to preserve.",
		},
		"output_path": map[string]any{
			"type":        "string",
			"description": "New file in the authorized KeyDock image directory. Use a relative name or an absolute path inside that directory. Existing files are preserved.",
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
