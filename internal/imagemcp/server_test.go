package imagemcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// Minimal valid 1x1 PNG and 1x1 JPEG fixtures.
var (
	tinyPNG = mustDecodeBase64("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGNgy3sGAAHYAVscOso8AAAAAElFTkSuQmCC")
	tinyJPG = mustDecodeBase64("/9j/4AAQSkZJRgABAQEASABIAAD/2wBDAP//////////////////////////////////////////////////////////////////////////////////////wgALCAABAAEBAREA/8QAFBABAAAAAAAAAAAAAAAAAAAAAP/aAAgBAQABPxA=")
)

func mustDecodeBase64(s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

func runRPCBatch(t *testing.T, srv Server, lines ...string) []rpcResponse {
	t.Helper()
	return runRPCBatchIn(t, srv, t.TempDir(), lines...)
}

func runRPCBatchIn(t *testing.T, srv Server, work string, lines ...string) []rpcResponse {
	t.Helper()
	in, requests := io.Pipe()
	replies, out := io.Pipe()
	defer requests.Close()
	defer replies.Close()
	done := make(chan error, 1)
	go func() {
		err := srv.Run(WithWorkspace(context.Background(), work), in, out)
		out.CloseWithError(err)
		done <- err
	}()
	dec := json.NewDecoder(replies)
	var responses []rpcResponse
	for _, line := range lines {
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(requests, line+"\n"); err != nil {
			t.Fatal(err)
		}
		if len(req.ID) > 0 {
			var resp rpcResponse
			if err := dec.Decode(&resp); err != nil {
				t.Fatal(err)
			}
			if string(resp.ID) != string(req.ID) {
				t.Fatalf("unexpected reply id %s for request %s", resp.ID, req.ID)
			}
			responses = append(responses, resp)
		}
	}
	requests.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return responses
}

func TestMCPHandshakeAndDiscoveryProbe(t *testing.T) {
	srv := Server{
		Version: "0.4.14",
		Profile: func() (string, string, error) { return "", "", errors.New("unused") },
	}
	resps := runRPCBatch(t, srv,
		// Codex 2026 probes "discover" first; -32601 lets it immediately send initialize on the same pipe.
		`{"jsonrpc":"2.0","id":0,"method":"discover","params":{}}`,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"codex","version":"1.0"}}}`,
		// Notifications have no id and must not produce any reply.
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
	)
	if len(resps) != 4 {
		t.Fatalf("expected 4 responses (skipping notification), got %d", len(resps))
	}
	if resps[0].Error == nil || resps[0].Error.Code != -32601 {
		t.Fatalf("expected -32601 for discover probe, got %+v", resps[0])
	}
	initBytes, _ := json.Marshal(resps[1].Result)
	if !bytes.Contains(initBytes, []byte(`"protocolVersion":"2025-03-26"`)) || !bytes.Contains(initBytes, []byte(`"version":"0.4.14"`)) {
		t.Fatalf("unexpected initialize result: %s", initBytes)
	}
	listBytes, _ := json.Marshal(resps[3].Result)
	if !bytes.Contains(listBytes, []byte(`"generate_image"`)) || !bytes.Contains(listBytes, []byte(`"edit_image"`)) {
		t.Fatalf("tools/list missing expected tools: %s", listBytes)
	}
}

func TestGenerateAndEditImageEndToEnd(t *testing.T) {
	const secret = "sk-keydock-secret-token"
	var sawGen, sawEdit bool

	gw := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"bad token ` + secret + `"}}`))
			return
		}
		switch r.URL.Path {
		case "/v1/images/generations":
			sawGen = true
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode generations body: %v", err)
			}
			if body["model"] != "gpt-image-2" || body["prompt"] != "lighthouse at dusk" || body["output_format"] != "png" {
				t.Errorf("unexpected generation payload: %+v", body)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"output_format": "png",
				"data": []map[string]any{{
					"b64_json":       base64.StdEncoding.EncodeToString(tinyPNG),
					"revised_prompt": "a coastal lighthouse at dusk",
				}},
			})
		case "/v1/images/edits":
			sawEdit = true
			mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mediaType != "multipart/form-data" {
				t.Errorf("expected multipart/form-data, got %q (%v)", r.Header.Get("Content-Type"), err)
			}
			mr := multipart.NewReader(r.Body, params["boundary"])
			var imageParts, maskParts int
			var model, prompt string
			for {
				part, err := mr.NextPart()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Errorf("read multipart: %v", err)
					break
				}
				data, _ := io.ReadAll(part)
				switch part.FormName() {
				case "model":
					model = string(data)
				case "prompt":
					prompt = string(data)
				case "image[]":
					imageParts++
					if ct := part.Header.Get("Content-Type"); ct != "image/png" && ct != "image/jpeg" {
						t.Errorf("unexpected image part Content-Type %q", ct)
					}
				case "mask":
					maskParts++
					if ct := part.Header.Get("Content-Type"); ct != "image/png" {
						t.Errorf("unexpected mask Content-Type %q", ct)
					}
				}
			}
			if model != "gpt-image-2" || prompt != "add warm clouds" || imageParts != 2 || maskParts != 1 {
				t.Errorf("unexpected edit form: model=%q prompt=%q images=%d masks=%d", model, prompt, imageParts, maskParts)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"output_format": "png",
				"data": []map[string]any{{
					"b64_json": base64.StdEncoding.EncodeToString(tinyPNG),
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer gw.Close()

	work := t.TempDir()
	genOut := filepath.Join(work, "nested", "lighthouse.png")
	src1 := filepath.Join(work, "src1.png")
	src2 := filepath.Join(work, "src2.jpg")
	mask := filepath.Join(work, "mask.png")
	editOut := filepath.Join(work, "edited.png")
	if err := os.WriteFile(src1, tinyPNG, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src2, tinyJPG, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mask, tinyPNG, 0600); err != nil {
		t.Fatal(err)
	}

	srv := Server{
		Version: "0.4.14",
		HTTP:    gw.Client(),
		Profile: func() (string, string, error) { return gw.URL + "/v1", secret, nil },
	}

	genCall, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "generate_image",
			"arguments": map[string]any{
				"prompt":      "lighthouse at dusk",
				"output_path": genOut,
			},
		},
	})
	editCall, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      11,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "edit_image",
			"arguments": map[string]any{
				"image_paths": []string{src1, src2},
				"mask_path":   mask,
				"prompt":      "add warm clouds",
				"output_path": editOut,
			},
		},
	})

	resps := runRPCBatchIn(t, srv, work, string(genCall), string(editCall))
	if !sawGen || !sawEdit || len(resps) != 2 {
		t.Fatalf("expected both generate and edit calls to succeed, got %+v", resps)
	}
	for i, target := range []string{genOut, editOut} {
		rawResp, _ := json.Marshal(resps[i].Result)
		if bytes.Contains(rawResp, []byte(`"isError":true`)) || !bytes.Contains(rawResp, []byte(`"type":"image"`)) {
			t.Fatalf("call %d returned unexpected payload: %s", i, rawResp)
		}
		saved, err := os.ReadFile(target)
		if err != nil || !bytes.Equal(saved, tinyPNG) {
			t.Fatalf("saved file %s mismatch: %v", target, err)
		}
	}
}

func TestSecurityRedactionRedirectAndSymlinkProtection(t *testing.T) {
	const secret = "sk-super-sensitive-credential"

	redirectTarget := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("credentialed request followed redirect to another handler")
	}))
	defer redirectTarget.Close()

	gw := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect/images/generations" {
			http.Redirect(w, r, redirectTarget.URL+"/steal", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream echoed ` + secret + ` in failure"}}`))
	}))
	defer gw.Close()

	work := t.TempDir()
	realFile := filepath.Join(work, "target.txt")
	if err := os.WriteFile(realFile, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(work, "link.png")
	hasSymlink := os.Symlink(realFile, linkPath) == nil

	// 1. Secret echoed by upstream must be redacted in MCP tool error text.
	srv := Server{
		HTTP:    gw.Client(),
		Profile: func() (string, string, error) { return gw.URL + "/v1", secret, nil },
	}
	call, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "generate_image",
			"arguments": map[string]any{
				"prompt":      "red square",
				"output_path": filepath.Join(work, "out.png"),
			},
		},
	})
	resps := runRPCBatchIn(t, srv, work, string(call))
	encoded, _ := json.Marshal(resps[0].Result)
	if bytes.Contains(encoded, []byte(secret)) || !bytes.Contains(encoded, []byte("[redacted]")) || !bytes.Contains(encoded, []byte(`"isError":true`)) {
		t.Fatalf("secret was not redacted from MCP error output: %s", encoded)
	}

	// 2. HTTP redirects must never be followed.
	redirectSrv := Server{
		HTTP:    gw.Client(),
		Profile: func() (string, string, error) { return gw.URL + "/redirect", secret, nil },
	}
	resps = runRPCBatchIn(t, redirectSrv, work, string(call))
	encoded, _ = json.Marshal(resps[0].Result)
	if !bytes.Contains(encoded, []byte("HTTP 302")) {
		t.Fatalf("expected HTTP 302 rejection without following redirect, got: %s", encoded)
	}

	// 3. Plain HTTP base URLs must be rejected before sending credentials.
	httpSrv := Server{
		HTTP:    gw.Client(),
		Profile: func() (string, string, error) { return "http://insecure.example.test/v1", secret, nil },
	}
	resps = runRPCBatchIn(t, httpSrv, work, string(call))
	encoded, _ = json.Marshal(resps[0].Result)
	if !bytes.Contains(encoded, []byte(`"isError":true`)) {
		t.Fatalf("expected non-HTTPS rejection, got: %s", encoded)
	}

	// 4. Symlink output_path must be rejected without touching the symlink target.
	if hasSymlink {
		symCall, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      2,
			"method":  "tools/call",
			"params": map[string]any{
				"name": "generate_image",
				"arguments": map[string]any{
					"prompt":      "red square",
					"output_path": linkPath,
				},
			},
		})
		resps = runRPCBatchIn(t, srv, work, string(symCall))
		encoded, _ = json.Marshal(resps[0].Result)
		if !bytes.Contains(encoded, []byte(`"isError":true`)) {
			t.Fatalf("expected symlink output_path rejection, got: %s", encoded)
		}
		if got, _ := os.ReadFile(realFile); string(got) != "keep" {
			t.Fatal("symlink target was modified")
		}
	}
}
