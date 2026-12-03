package imagemcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestSlowImageCallsRespectCancellationAndDisconnect(t *testing.T) {
	work := t.TempDir()
	started := make(chan string, maxActiveImageCalls)
	stopped := make(chan string, maxActiveImageCalls)
	unblock := make(chan struct{})
	gateway := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var args struct{ Prompt string }
		if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
			t.Errorf("invalid gateway request: %v", err)
			return
		}
		started <- args.Prompt
		select {
		case <-r.Context().Done():
			stopped <- args.Prompt
		case <-unblock:
		}
	}))
	defer gateway.Close()
	defer close(unblock)

	srv := Server{
		HTTP:    gateway.Client(),
		Profile: func() (string, string, error) { return gateway.URL + "/v1", "test-key", nil },
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	done := make(chan error, 1)
	go func() { done <- srv.Run(WithWorkspace(context.Background(), work), server, server) }()
	replies := json.NewDecoder(client)
	send := func(line string) {
		t.Helper()
		if _, err := io.WriteString(client, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	expectReply := func(id string) rpcResponse {
		t.Helper()
		var resp rpcResponse
		if err := replies.Decode(&resp); err != nil {
			t.Fatal(err)
		}
		if string(resp.ID) != id || resp.Error != nil {
			t.Fatalf("expected reply for %s, got %+v", id, resp)
		}
		return resp
	}
	expectEvent := func(events <-chan string, want string) {
		t.Helper()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("gateway event %q, want %q", got, want)
			}
		case <-time.After(4 * time.Second):
			t.Fatalf("timed out waiting for gateway event %s", want)
		}
	}
	send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"generate_image","arguments":{"prompt":"first","output_path":"first.png"}}}`)
	expectEvent(started, "first")
	send(`{"jsonrpc":"2.0","id":"second","method":"tools/call","params":{"name":"generate_image","arguments":{"prompt":"second","output_path":"second.png"}}}`)
	expectEvent(started, "second")
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"generate_image","arguments":{"prompt":"extra","output_path":"extra.png"}}}`)
	if result, _ := expectReply("3").Result.(map[string]any); result["isError"] != true {
		t.Fatal("additional image call exceeded the concurrency limit")
	}

	send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"second","reason":"user cancelled"}}`)
	expectEvent(stopped, "second")
	send(`{"jsonrpc":"2.0","id":4,"method":"ping"}`)
	expectReply("4")

	// The peer has gone away while its other call is still active.
	client.Close()
	expectEvent(stopped, "first")
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("stdio server did not exit on disconnect")
	}
	files, err := os.ReadDir(work)
	if err != nil || len(files) != 0 {
		t.Fatalf("cancelled tools left files: %v (%v)", files, err)
	}
}

func TestCancelledRequestCannotPublishCompletedImage(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	call := &imageCall{stop: stop}
	ctx = context.WithValue(ctx, imageCallKey{}, call)
	call.cancel()
	err := commitImage(ctx, func() error {
		t.Fatal("published output after cancellation")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("commitImage returned %v", err)
	}
}
