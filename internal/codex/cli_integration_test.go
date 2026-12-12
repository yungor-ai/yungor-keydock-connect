//go:build darwin || windows

package codex

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yungor-ai/yungor-keydock-connect/internal/imagemcp"
)

const fixtureKey = "synthetic-fixture-credential"
const fixtureReply = "fixture-gateway-ok"
const fixtureImagePrompt = "fixture lighthouse"
const fixtureEditPrompt = "change the fixture lighthouse color"

func encodeFixturePNG(t *testing.T, red uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: red, A: 255})
	var output bytes.Buffer
	if err := png.Encode(&output, img); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

// The parent and its subprocess share only synthetic enrollment state in the
// temporary Codex profile. The fixture needs no OS keychain or device credentials.
func fixtureStore() storage {
	identity := func(data []byte) ([]byte, error) { return data, nil }
	return storage{seal: identity, open: identity, executable: os.Executable}
}

// Let Codex launch the real MCP server implementation from this test executable.
// Its TLS client trusts only the gateway certificate inside the isolated profile.
func TestMain(m *testing.M) {
	if len(os.Args) != 2 || (os.Args[1] != "--credential" && os.Args[1] != "--mcp") {
		os.Exit(m.Run())
	}
	profile := os.Getenv("CODEX_HOME")
	pemData, err := os.ReadFile(filepath.Join(profile, "fixture-ca.pem"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "isolated fixture certificate unavailable")
		os.Exit(1)
	}
	store := fixtureStore()
	stateDir := filepath.Join(profile, "fixture-state")
	if os.Args[1] == "--credential" {
		key, err := store.credential(stateDir)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stdout, key)
		return
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pemData) {
		fmt.Fprintln(os.Stderr, "isolated fixture certificate invalid")
		os.Exit(1)
	}
	worker := imagemcp.Server{
		Version: "test",
		HTTP: &http.Client{Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots},
		}},
		Profile: func() (string, string, error) { return store.imageProfile(profile, stateDir) },
	}
	workspace, err := imagemcp.SetupWorkspace("", os.Getenv("KEYDOCK_IMAGE_WORKSPACE"), profile)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := worker.Run(imagemcp.WithWorkspace(context.Background(), workspace), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type fixtureCodexTool struct {
	Name, Type string
	Tools      []fixtureCodexTool
}

type codexRPCMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type codexTestSession struct {
	ctx      context.Context
	write    *json.Encoder
	messages <-chan codexRPCMessage
}

func (s codexTestSession) send(t *testing.T, id any, method string, params any) {
	t.Helper()
	request := map[string]any{"jsonrpc": "2.0", "method": method}
	if id != nil {
		request["id"] = id
	}
	if params != nil {
		request["params"] = params
	}
	if err := s.write.Encode(request); err != nil {
		t.Fatalf("send Codex %s: %v", method, err)
	}
}

func (s codexTestSession) next(t *testing.T) codexRPCMessage {
	t.Helper()
	select {
	case msg, ok := <-s.messages:
		if !ok {
			t.Fatal("Codex app-server closed its protocol stream")
		}
		return msg
	case <-s.ctx.Done():
		t.Fatal("Codex app-server did not finish before the timeout")
	}
	panic("unreachable")
}

func (s codexTestSession) wait(t *testing.T, id string, out any) {
	t.Helper()
	for {
		msg := s.next(t)
		if string(msg.ID) != id {
			continue
		}
		if msg.Error != nil {
			t.Fatalf("Codex RPC %s: %s", id, msg.Error.Message)
		}
		if err := json.Unmarshal(msg.Result, out); err != nil {
			t.Fatalf("decode Codex RPC %s: %v", id, err)
		}
		return
	}
}

func startCodexTestSession(t *testing.T, codexExe, dir, profile, ca string) codexTestSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	args := []string{"app-server", "--strict-config", "--disable", "plugins", "-c", `web_search="disabled"`}
	host := os.Getenv("KEYDOCK_CODEX_TEST_CODE_MODE_HOST")
	if host == "" {
		filename := "codex-code-mode-host"
		if runtime.GOOS == "windows" {
			filename += ".exe"
		}
		for _, candidate := range []string{filepath.Join(filepath.Dir(codexExe), filename), filepath.Join(filepath.Dir(codexExe), "..", "..", "..", "bin", filename)} {
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
				host = candidate
				break
			}
		}
	}
	if host != "" {
		hostProcess := exec.CommandContext(ctx, host, "--listen", "grpc://127.0.0.1:0")
		pipe, err := hostProcess.StdoutPipe()
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		if err := hostProcess.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		t.Cleanup(func() { cancel(); _ = hostProcess.Wait() })
		announced := make(chan string, 1)
		go func() {
			scan := bufio.NewScanner(pipe)
			scan.Scan()
			announced <- scan.Text()
			io.Copy(io.Discard, pipe)
		}()
		select {
		case hostURL := <-announced:
			if !strings.HasPrefix(hostURL, "http://127.0.0.1:") {
				t.Fatalf("invalid fixture code host announcement: %q", hostURL)
			}
			args = append(args, "--code-mode-host", hostURL)
		case <-ctx.Done():
			t.Fatal("fixture code host did not listen")
		}
	}
	command := codexExe
	if runtime.GOOS == "darwin" {
		policy := `(version 1) (allow default) (deny network-outbound) (allow network-outbound (remote ip "localhost:*")) (allow network-outbound (remote unix-socket))`
		args = append([]string{"-p", policy, codexExe}, args...)
		command = "/usr/bin/sandbox-exec"
	}
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CODEX_HOME="+profile, "CFFIXED_USER_HOME="+dir, "CODEX_CA_CERTIFICATE="+ca,
		"KEYDOCK_IMAGE_WORKSPACE="+filepath.Join(dir, "images"), "SSL_CERT_FILE="+ca, "HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1", "ALL_PROXY=http://127.0.0.1:1", "NO_PROXY=localhost,127.0.0.1,::1")
	stderr, err := os.Create(filepath.Join(dir, "codex-stderr.log"))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	cmd.Stderr = stderr
	op, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		stderr.Close()
		t.Fatal(err)
	}
	ip, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		stderr.Close()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		stderr.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		_ = ip.Close()
		_ = cmd.Wait()
		_ = stderr.Close()
		if t.Failed() {
			if log, err := os.ReadFile(stderr.Name()); err == nil {
				t.Log(strings.ReplaceAll(string(log), fixtureKey, "[synthetic]"))
			}
		}
	})
	messages := make(chan codexRPCMessage, 16)
	go func() {
		defer close(messages)
		decoder := json.NewDecoder(op)
		for {
			var msg codexRPCMessage
			if decoder.Decode(&msg) != nil {
				return
			}
			select {
			case messages <- msg:
			case <-ctx.Done():
				return
			}
		}
	}()
	return codexTestSession{ctx: ctx, write: json.NewEncoder(ip), messages: messages}
}

func sendFixtureTurn(w http.ResponseWriter, responseID string, item map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": responseID, "status": "in_progress", "output": []any{}}},
		{"type": "response.output_item.added", "output_index": 0, "item": item},
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": map[string]any{"id": responseID, "status": "completed", "output": []any{item}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 5, "total_tokens": 15}}},
	} {
		raw, _ := json.Marshal(event)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], raw)
		w.(http.Flusher).Flush()
	}
}

// TestInstalledCodexWithLocalGateway requires a native Codex CLI binary and
// exercises its desktop app-server entry against the actual Go MCP server.
func TestInstalledCodexWithLocalGateway(t *testing.T) {
	binary := os.Getenv("KEYDOCK_CODEX_TEST_BINARY")
	if binary == "" {
		t.Skip("set KEYDOCK_CODEX_TEST_BINARY to opt in")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("expected absolute native binary path")
	}
	dir := t.TempDir()
	profile := filepath.Join(dir, "isolated-codex")
	imageDir := filepath.Join(dir, "images")
	if err := os.Mkdir(imageDir, 0700); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(imageDir, "generated.png")
	const model = "gpt-6.2-sol"
	var responses, generated, edited atomic.Int32
	generatedPNG := encodeFixturePNG(t, 11)
	editedPNG := encodeFixturePNG(t, 181)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fixtureKey {
			http.Error(w, "missing synthetic auth", 401)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"models":[]}`)
		case "/v1/images/generations":
			var args struct{ Prompt, Model string }
			if err := json.NewDecoder(r.Body).Decode(&args); err != nil || args.Prompt != fixtureImagePrompt || args.Model != "gpt-image-2" {
				http.Error(w, "unexpected image request", 422)
				return
			}
			generated.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"output_format":"png","data":[{"b64_json":%q}]}`, base64.StdEncoding.EncodeToString(generatedPNG))
		case "/v1/images/edits":
			file, _, err := r.FormFile("image")
			if err != nil {
				http.Error(w, "missing generated source image", 422)
				return
			}
			defer file.Close()
			data, err := io.ReadAll(io.LimitReader(file, 1<<20))
			if err != nil || !bytes.Equal(data, generatedPNG) || r.FormValue("prompt") != fixtureEditPrompt || r.FormValue("model") != "gpt-image-2" {
				http.Error(w, "unexpected image edit request", 422)
				return
			}
			edited.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"output_format":"png","data":[{"b64_json":%q}]}`, base64.StdEncoding.EncodeToString(editedPNG))
		case "/v1/responses":
			var request struct {
				Model string
				Tools []fixtureCodexTool
				Input json.RawMessage
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Model != model || bytes.Contains(request.Input, []byte("--imagegen")) {
				http.Error(w, "unexpected Codex request", 422)
				return
			}
			if edited.Load() > 0 {
				if !bytes.Contains(request.Input, []byte("Saved image")) {
					t.Error("Codex did not submit its image-edit tool result")
				}
				responses.Add(1)
				sendFixtureTurn(w, "fixture-done", map[string]any{"type": "message", "id": "msg_test", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": fixtureReply, "annotations": []any{}}}})
				return
			}
			action, callID := "generate_image", "fixture-generate-call"
			arguments := map[string]any{"prompt": fixtureImagePrompt, "output_path": "generated.png"}
			if generated.Load() > 0 {
				if !bytes.Contains(request.Input, []byte("Saved image")) {
					http.Error(w, "image tool result was missing", 422)
					return
				}
				action, callID = "edit_image", "fixture-edit-call"
				arguments = map[string]any{"prompt": fixtureEditPrompt, "image_paths": []string{"generated.png"}, "output_path": "edited.png"}
			}
			if bytes.Contains(request.Input, []byte(callID)) {
				http.Error(w, "MCP operation did not reach the fixture image gateway", 422)
				return
			}
			var history []struct {
				Type  string
				Tools []fixtureCodexTool
			}
			_ = json.Unmarshal(request.Input, &history)
			for _, input := range history {
				if input.Type == "additional_tools" {
					request.Tools = append(request.Tools, input.Tools...)
				}
			}
			var execNamespace string
			tools := append([]fixtureCodexTool(nil), request.Tools...)
			for _, tool := range request.Tools {
				if tool.Name == "functions" && tool.Type == "namespace" {
					tools = append(tools, tool.Tools...)
					execNamespace = "functions"
				}
			}
			for _, tool := range tools {
				if tool.Name != "exec" || tool.Type != "custom" {
					continue
				}
				encoded, _ := json.Marshal(arguments)
				script := fmt.Sprintf("const tool = ALL_TOOLS.find(t => t.name.endsWith(%q)); text(await tools[tool.name](%s));", action, encoded)
				responses.Add(1)
				sendFixtureTurn(w, callID, map[string]any{"type": "custom_tool_call", "call_id": callID, "name": "exec", "namespace": execNamespace, "input": script})
				return
			}
			names := make([]string, 0, len(request.Tools))
			for _, tool := range tools {
				names = append(names, tool.Type+":"+tool.Name)
			}
			t.Logf("default model outbound tools: %v", names)
			http.Error(w, "default model did not expose Codex Code Mode", 422)
		default:
			http.NotFound(w, r)
		}
	}))
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := &x509.Certificate{SerialNumber: big.NewInt(1), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	root.Subject.CommonName = "KeyDock offline fixture CA"
	caDER, err := x509.CreateCertificate(rand.Reader, root, root, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, NotBefore: root.NotBefore, NotAfter: root.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, root, &leafKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER, caDER}, PrivateKey: leafKey}}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	defer server.Close()
	if err := fixtureStore().apply(profile, filepath.Join(profile, "fixture-state"), server.URL+"/v1", model, fixtureKey); err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(profile, "fixture-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0600); err != nil {
		t.Fatal(err)
	}
	// Codex persists the user's tool decision after Connect has recorded the
	// managed configuration digest. The next real MCP process must accept it.
	config := filepath.Join(profile, "config.toml")
	mustWrite(t, config, read(t, config)+"\n[mcp_servers.keydock-connect.tools.generate_image]\napproval_mode = \"approve\"\n")
	codex := startCodexTestSession(t, binary, dir, profile, ca)
	codex.send(t, 0, "initialize", map[string]any{"clientInfo": map[string]any{"name": "keydock-qa", "version": "1.0"}})
	var initialized json.RawMessage
	codex.wait(t, "0", &initialized)
	codex.send(t, nil, "initialized", nil)
	codex.send(t, 1, "mcpServerStatus/list", map[string]string{"serverName": "keydock-connect"})
	var inventory struct {
		Data []struct {
			Name  string
			Tools map[string]json.RawMessage
		}
	}
	codex.wait(t, "1", &inventory)
	if len(inventory.Data) != 1 || inventory.Data[0].Name != "keydock-connect" || len(inventory.Data[0].Tools["generate_image"]) == 0 || len(inventory.Data[0].Tools["edit_image"]) == 0 {
		t.Fatal("Codex did not discover the two configured image tools")
	}
	codex.send(t, 2, "thread/start", map[string]any{"cwd": dir, "ephemeral": true, "sandbox": "read-only", "approvalPolicy": "on-request"})
	var thread struct {
		Model  string
		Thread struct{ ID string }
	}
	codex.wait(t, "2", &thread)
	if thread.Model != model || thread.Thread.ID == "" {
		t.Fatalf("did not enroll expected default model, got %q", thread.Model)
	}
	codex.send(t, 3, "turn/start", map[string]any{"threadId": thread.Thread.ID, "input": []any{map[string]any{"type": "text", "text": "Generate the fixture lighthouse PNG and edit it using the KeyDock Connect image tools."}}})
	var turn json.RawMessage
	codex.wait(t, "3", &turn)
	for {
		msg := codex.next(t)
		if msg.Method == "mcpServer/elicitation/request" {
			var approval struct {
				ServerName string
				Meta       struct {
					Kind     string `json:"codex_approval_kind"`
					ToolName string `json:"tool_name"`
				} `json:"_meta"`
			}
			if err := json.Unmarshal(msg.Params, &approval); err != nil || approval.ServerName != "keydock-connect" || approval.Meta.Kind != "mcp_tool_call" || approval.Meta.ToolName != "edit_image" {
				t.Fatalf("unexpected Codex approval request for %q", approval.Meta.ToolName)
			}
			if err := codex.write.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"action": "accept", "content": map[string]any{}}}); err != nil {
				t.Fatal(err)
			}
		}
		if msg.Method != "turn/completed" {
			continue
		}
		if !bytes.Contains(msg.Params, []byte(`"status":"completed"`)) {
			t.Fatal("Codex turn did not complete")
		}
		break
	}
	for _, want := range []struct {
		Path  string
		Bytes []byte
	}{{output, generatedPNG}, {filepath.Join(imageDir, "edited.png"), editedPNG}} {
		data, err := os.ReadFile(want.Path)
		if err != nil || !bytes.Equal(data, want.Bytes) {
			t.Fatalf("unexpected output for %s: %v", filepath.Base(want.Path), err)
		}
	}
	if generated.Load() != 1 || edited.Load() != 1 || responses.Load() != 3 {
		t.Fatalf("unexpected fixture request counts (generation %d, editing %d, text %d)", generated.Load(), edited.Load(), responses.Load())
	}
	t.Logf("%s completed a Codex turn with the real MCP worker: persisted generation approval, one successful edit, both files byte-exact", model)
}

// The installed CLI sees only a synthetic API key in a disposable file store.
// No login request, OS credential, or real gateway is required.
func TestInstalledCodexResetLogin(t *testing.T) {
	binary := os.Getenv("KEYDOCK_CODEX_TEST_BINARY")
	if binary == "" {
		t.Skip("set KEYDOCK_CODEX_TEST_BINARY to opt in")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("expected absolute native binary path")
	}
	root, profile, dir := t.TempDir(), t.TempDir(), t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "CFFIXED_USER_HOME", "CODEX_HOME"} {
		t.Setenv(key, root)
	}
	for _, key := range []string{"OPENAI_API_KEY", "CODEX_API_KEY", "CODEX_AUTH_JSON", "CODEX_ACCESS_TOKEN"} {
		t.Setenv(key, "")
	}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		t.Setenv(key, "http://127.0.0.1:1")
	}
	const config = "cli_auth_credentials_store = 'file'\n"
	mustWrite(t, filepath.Join(root, "config.toml"), config)
	mustWrite(t, filepath.Join(profile, "config.toml"), config)
	const login = `{"auth_mode":"apikey","OPENAI_API_KEY":"sk-synthetic-offline-test"}`
	mustWrite(t, filepath.Join(profile, "auth.json"), login)
	status := func(loggedIn bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "login", "status")
		cmd.Dir = profile
		cmd.Env = append(cmd.Environ(), "CODEX_HOME="+profile)
		out, err := cmd.CombinedOutput()
		if loggedIn {
			if err != nil {
				t.Fatalf("CLI did not recognize the fixture: %v", err)
			}
		} else if err == nil || !strings.Contains(strings.ToLower(string(out)), "not logged in") {
			t.Fatal("CLI did not confirm the signed-out state")
		}
	}
	status(true)
	store := testStore(t)
	if err := store.apply(profile, dir, gateway, "assigned", fixtureKey); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, stateName)); err != nil {
		t.Fatal(err)
	}
	if err := store.resetLogin(t.Context(), profile, dir, nil); err != nil {
		t.Fatal(err)
	}
	status(false)
	// Exercise the command used for OS stores, still pointing it exclusively
	// at this disposable file profile to avoid accessing a real keychain.
	mustWrite(t, filepath.Join(profile, "auth.json"), login)
	status(true)
	if err := runLogout(t.Context(), binary, profile); err != nil {
		t.Fatal(err)
	}
	status(false)
	if read(t, filepath.Join(root, "config.toml")) != config {
		t.Fatal("changed the inherited home")
	}
}
