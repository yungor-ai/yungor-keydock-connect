package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const device = "fixture-device-key"
const api = "fixture-api-key"

func registration() map[string]any {
	return map[string]any{"schema_version": 1, "device_name": "Office laptop", "api_base_url": "https://model.example.test/custom/v1", "api_key": api, "model": "test-model", "subscription_url": "https://example.test/device?format=clash"}
}
func TestFetchScopedDevice(t *testing.T) {
	var expected = registration()
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.String() != "/company/api/connect/v1/device" || r.Header.Get("Authorization") != "Bearer "+device {
			t.Error("unexpected method, scope or credential")
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != "{}" {
			t.Error("unexpected request")
		}
		json.NewEncoder(w).Encode(expected)
	}))
	defer s.Close()
	c := Client{HTTP: s.Client()}
	fetch := func() (DeviceConfig, error) { return c.Fetch(context.Background(), s.URL+"/company/", device) }
	for _, available := range []any{registration()["subscription_url"], "", nil} {
		expected["subscription_url"] = available
		p, err := fetch()
		if err != nil {
			t.Fatal(err)
		}
		if p.Key != api || p.DeviceName != "Office laptop" || p.Model != "test-model" || p.ModelSource != ModelSourceServer || p.BaseURL != "https://model.example.test/custom/v1" {
			t.Fatal("profile mismatch")
		}
		if u, _ := available.(string); p.SubscriptionURL != u {
			t.Fatal("subscription mismatch")
		}
	}
	for _, entry := range []struct {
		name  string
		value any
	}{{"schema_version", 2}, {"model", " "}, {"model", 42}, {"api_key", ""}, {"api_key", device}, {"api_base_url", "http://example.test"}, {"subscription_url", "https://secret@example.test/private"}, {"subscription_url", 42}} {
		expected = registration()
		expected[entry.name] = entry.value
		_, err := fetch()
		if got := diagnosticClass(err); got != "invalid_device_config" {
			t.Errorf("%s: diagnostic class = %q, error = %v", entry.name, got, err)
		}
	}
	expected = registration()
	delete(expected, "subscription_url")
	if _, err := fetch(); diagnosticClass(err) != "invalid_device_config" {
		t.Fatalf("missing subscription field: diagnostic class = %q, error = %v", diagnosticClass(err), err)
	}
}

func TestFetchOptionalAccountUsername(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
		want  string
	}{
		{name: "account", value: "demo-user", want: "demo-user"},
		{name: "account alias with prefix", value: "kd_service", want: "kd_service"},
		{name: "owner name", value: "测试 用户", want: "测试 用户"},
		{name: "older server"},
		{name: "wrong type", value: 10},
		{name: "control character", value: "demo\nuser"},
		{name: "surrounding spaces", value: " demo-user "},
		{name: "oversized", value: strings.Repeat("u", 255)},
		{name: "device key", value: device},
		{name: "device key in name", value: "User " + device},
		{name: "API key", value: api},
		{name: "API key in name", value: "User " + api},
		{name: "legacy generated username", value: "kd_" + strings.Repeat("a", 48)},
		{name: "other device key", value: "User kdc1_" + strings.Repeat("a", 54)},
		{name: "CLIProxyAPI key", value: "User kd_" + strings.Repeat("b", 64)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := registration()
			if tc.value != nil {
				reply["account_username"] = tc.value
			}
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				json.NewEncoder(w).Encode(reply)
			}))
			defer s.Close()
			got, err := (Client{HTTP: s.Client()}).Fetch(t.Context(), s.URL, device)
			if err != nil || got.AccountUsername != tc.want {
				t.Fatalf("unexpected account label or fetch error: %v", err)
			}
		})
	}
}

func TestFetchDefaultsUnassignedModel(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(map[string]any)
	}{
		{"omitted", func(p map[string]any) { delete(p, "model") }},
		{"empty", func(p map[string]any) { p["model"] = "" }},
		{"null", func(p map[string]any) { p["model"] = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := registration()
			tc.set(profile)
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				json.NewEncoder(w).Encode(profile)
			}))
			defer s.Close()
			got, err := (Client{HTTP: s.Client()}).Fetch(context.Background(), s.URL, device)
			if err != nil || got.Model != "gpt-6.2-sol" || got.ModelSource != ModelSourceFallback || got.Key != api {
				t.Fatalf("model fallback failed: model %q, error %v", got.Model, err)
			}
		})
	}
}

func TestListModelsUsesSavedGatewayAndAPIKey(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/prefix/v1/models" || r.Header.Get("Authorization") != "Bearer "+api {
			t.Error("unexpected catalog request")
		}
		body := map[string]any{"data": []map[string]string{{"id": "second"}, {"id": "first"}, {"id": "first"}, {"id": " "}, {"id": api}}}
		json.NewEncoder(w).Encode(body)
	}))
	defer server.Close()
	actual, err := (Client{HTTP: server.Client()}).ListModels(t.Context(), Profile{BaseURL: server.URL + "/prefix/v1/", Key: api})
	if err != nil || !slices.Equal(actual, []Model{{ID: "first"}, {ID: "second"}}) {
		t.Fatalf("got %v, %v", actual, err)
	}
}

func TestListModelsReadsExplicitTextCapabilities(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":[
			{"id":"listed-only"},
			{"id":"malformed","supported_endpoints":{}},
			{"id":"image-only","output_modalities":["image"]},
			{"id":"embedding-only","supported_endpoints":["/v1/embeddings"]},
			{"id":"chat-only","supported_endpoints":["/v1/chat/completions"]},
			{"id":"responses","supported_endpoints":["/v1/responses"]},
			{"id":"text-modalities","modalities":{"status":"known","input":["text","image"],"output":["text"]}},
			{"id":"metadata-unknown","modalities":{"status":"unknown","output":["image"]}},
			{"id":"contradictory","supported_endpoints":["/responses"],"output_modalities":["image"]},
			{"id":"repeated","supported_endpoints":["/responses"]},
			{"id":"repeated","supported_endpoints":["/v1/chat/completions"]}
		]}`)
	}))
	defer server.Close()
	got, err := (Client{HTTP: server.Client()}).ListModels(t.Context(), Profile{BaseURL: server.URL, Key: api})
	if err != nil {
		t.Fatal(err)
	}
	want := []Model{
		{ID: "chat-only", Text: TextUnsupported},
		{ID: "contradictory", Text: TextUnsupported},
		{ID: "embedding-only", Text: TextUnsupported},
		{ID: "image-only", Text: TextUnsupported},
		{ID: "listed-only"},
		{ID: "malformed"},
		{ID: "metadata-unknown"},
		{ID: "repeated"},
		{ID: "responses", Text: TextSupported},
		{ID: "text-modalities"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("model capabilities = %#v, want %#v", got, want)
	}
}

func TestListModelsUsesCodexVisibilityForExactStandardCatalogIDs(t *testing.T) {
	for _, extended := range []string{"supported", "unavailable"} {
		t.Run(extended, func(t *testing.T) {
			var catalogRequests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+api {
					t.Error("catalog or visibility request used a different endpoint or key")
				}
				if r.URL.RawQuery == "" {
					io.WriteString(w, `{"data":[{"id":"legacy"},{"id":"alias"},{"id":"conflicting"},{"id":"already-explicit","supported_endpoints":["/responses"]}]}`)
					return
				}
				catalogRequests.Add(1)
				if r.URL.RawQuery != "client_version=cpa" {
					t.Error("unexpected catalog extension query")
				}
				if extended == "unavailable" {
					http.Error(w, "optional extension is unavailable", http.StatusNotFound)
					return
				}
				io.WriteString(w, `{"models":[{"slug":"alias","visibility":"hide"},{"slug":"not-listed","visibility":"list"},{"slug":"conflicting","visibility":"hide"},{"slug":"conflicting","visibility":"list"}]}`)
			}))
			defer server.Close()
			got, err := (Client{HTTP: server.Client()}).ListModels(t.Context(), Profile{BaseURL: server.URL + "/v1", Key: api})
			want := []Model{
				{ID: "alias", CodexHidden: extended == "supported"},
				{ID: "already-explicit", Text: TextSupported},
				{ID: "conflicting"},
				{ID: "legacy"},
			}
			if err != nil || !slices.Equal(got, want) || catalogRequests.Load() != 1 {
				t.Fatalf("model catalog = %#v, error %v", got, err)
			}
		})
	}
}

func TestRejectsRedirectAndExcessiveResponses(t *testing.T) {
	var leaked atomic.Bool
	var mode string
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/private":
			leaked.Store(true)
			w.Write([]byte(api))
		case mode == "redirect":
			http.Redirect(w, r, "/private", http.StatusTemporaryRedirect)
		case mode == "too large":
			io.WriteString(w, strings.Repeat("x", 65<<10))
		case mode == "bad encoding":
			w.Write([]byte{0xff})
		default:
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, r.Header.Get("Authorization"))
		}
	}))
	defer s.Close()
	httpClient := s.Client()
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { leaked.Store(true); return nil }
	c := Client{HTTP: httpClient}
	for _, m := range []string{"redirect", "too large", "bad encoding", "unauthorized"} {
		mode = m
		_, err := c.Fetch(context.Background(), s.URL, device)
		if err == nil || strings.Contains(err.Error(), device) || strings.Contains(err.Error(), api) {
			t.Fatal(m)
		}
		if m == "too large" && diagnosticClass(err) != "response_too_large" {
			t.Fatalf("oversized response: diagnostic class = %q", diagnosticClass(err))
		}
		if m == "bad encoding" && diagnosticClass(err) != "invalid_response_encoding" {
			t.Fatalf("invalid UTF-8: diagnostic class = %q", diagnosticClass(err))
		}
	}
	mode = "redirect"
	if err := c.TestModel(context.Background(), Profile{BaseURL: s.URL, Model: "m", Key: api}); err == nil {
		t.Fatal("model redirect accepted")
	}
	if _, err := c.ListModels(context.Background(), Profile{BaseURL: s.URL, Key: api}); err == nil {
		t.Fatal("model catalog redirect accepted")
	}
	if leaked.Load() {
		t.Fatal("credential-bearing redirect followed")
	}
}
func TestRejectsUnsafeEntryURLs(t *testing.T) {
	c := Client{}
	for _, u := range []string{"http://server.invalid", "https://user:pass@server.invalid", "https://server.invalid#frag", "https://server.invalid?", "https://server.invalid?key=secret", "https://server.invalid/#"} {
		if _, err := c.Fetch(context.Background(), u, device); diagnosticClass(err) != "invalid_server_url" {
			t.Fatalf("invalid endpoint: diagnostic class = %q, error = %v", diagnosticClass(err), err)
		}
	}
}
func TestModelRequiresCompletedNonemptyGeneration(t *testing.T) {
	cases := []struct {
		name, typ, body string
		success         bool
	}{
		{"json", "application/json", `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"OK"}]}]}`, true},
		{"sse", "text/event-stream", "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"OK\"}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n", true},
		{"incomplete", "application/json", `{"status":"incomplete","output":[{"type":"message","content":[{"type":"output_text","text":"partial"}]}]}`, false},
		{"empty", "application/json", `{"status":"completed","output":[]}`, false},
		{"embedded error", "application/json", `{"status":"completed","error":{"message":"fixture-api-key"},"output":[{"type":"message","content":[{"type":"output_text","text":"ignored"}]}]}`, false},
		{"deltas only", "text/event-stream", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\ndata: [DONE]\n\n", false},
		{"failed stream", "text/event-stream", "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"message\":\"fixture-api-key\"}}}\n\n", false},
		{"no real endpoint", "text/html", "<body>successful</body>", false},
	}
	for _, tc := range []struct {
		name, body string
		success    bool
	}{
		// Some gateways close the stream without the trailing blank separator
		// after the final data line; that buffered event must still be parsed.
		{"sse without trailing blank line", "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"OK\"}]}]}}", true},
		{"sse deltas then completed at eof", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"OK\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}", true},
		{"sse completed without text at eof", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}", false},
		{"sse truncated json at eof", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"compl", false},
	} {
		t.Run("eof "+tc.name, func(t *testing.T) {
			if (completedStream(strings.NewReader(tc.body)) == nil) != tc.success {
				t.Fatalf("unexpected result for %q", tc.body)
			}
		})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/prefix/v1/responses" || r.Header.Get("Authorization") != "Bearer "+api {
					t.Error("not an authenticated Responses generation")
				}
				var v map[string]any
				if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
					t.Error(err)
				}
				if v["model"] != "assigned-model" || v["store"] != false || v["stream"] != true || v["max_output_tokens"] != float64(64) {
					t.Error("invalid test input")
				}
				w.Header().Set("Content-Type", tc.typ)
				io.WriteString(w, tc.body)
			}))
			defer s.Close()
			err := (Client{HTTP: s.Client()}).TestModel(context.Background(), Profile{Key: api, Model: "assigned-model", BaseURL: s.URL + "/prefix/v1/"})
			if (err == nil) != tc.success || err != nil && strings.Contains(err.Error(), api) {
				t.Fatalf("unexpected result %v", err)
			}
			if !tc.success && (!errors.Is(err, ErrNoCompletion) || diagnosticClass(err) != "model_no_completion") {
				t.Fatalf("incomplete reply: diagnostic class = %q, error = %v", diagnosticClass(err), err)
			}
		})
	}
}

type modelTestTransport func(*http.Request) (*http.Response, error)

func (transport modelTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

type pendingModelBody struct {
	ctx     context.Context
	started chan struct{}
}

func (body pendingModelBody) Read([]byte) (int, error) {
	close(body.started)
	<-body.ctx.Done()
	return 0, body.ctx.Err()
}

func (pendingModelBody) Close() error { return nil }

func TestModelKeepsCancellationWhileReadingResponse(t *testing.T) {
	for _, contentType := range []string{"application/json", "text/event-stream"} {
		t.Run(contentType, func(t *testing.T) {
			started := make(chan struct{})
			client := Client{HTTP: &http.Client{Transport: modelTestTransport(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{contentType}},
					Body:       pendingModelBody{ctx: req.Context(), started: started},
				}, nil
			})}}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- client.TestModel(ctx, Profile{BaseURL: "https://fixture.example.test", Key: api, Model: "fixture-model"})
			}()
			select {
			case <-started:
				cancel()
			case <-ctx.Done():
				t.Fatal("response body was not read")
			}
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("reading the response obscured cancellation: %v", err)
			}
		})
	}
}

type brokenStream struct{}

func (brokenStream) Read([]byte) (int, error) {
	return 0, fmt.Errorf("transport error containing %s: %w", api, io.ErrUnexpectedEOF)
}

func diagnosticClass(err error) string {
	var classified interface{ DiagnosticClass() string }
	if errors.As(err, &classified) {
		return classified.DiagnosticClass()
	}
	return ""
}

func TestResponseReadFailuresKeepDiagnosticCause(t *testing.T) {
	const base = "https://fixture.example.test"
	p := Profile{BaseURL: base, Key: api, Model: "fixture-model"}
	client := Client{HTTP: &http.Client{Transport: modelTestTransport(func(req *http.Request) (*http.Response, error) {
		response := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(brokenStream{})}
		if req.URL.Path == "/responses" {
			response.Header = http.Header{"Content-Type": {"text/event-stream"}}
		}
		return response, nil
	})}}
	_, err := client.Fetch(t.Context(), base, device)
	if !errors.Is(err, io.ErrUnexpectedEOF) || diagnosticClass(err) != "response_read_failed" ||
		err.Error() != "服务响应无效或超出大小限制" {
		t.Errorf("device reply: diagnostic class = %q, error = %v", diagnosticClass(err), err)
	}
	err = client.TestModel(t.Context(), p)
	if !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(err, ErrNoCompletion) ||
		diagnosticClass(err) != "response_read_failed" || err.Error() != ErrNoCompletion.Error() {
		t.Errorf("model stream: diagnostic class = %q, error = %v", diagnosticClass(err), err)
	}
}
