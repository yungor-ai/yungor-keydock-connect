package proxy

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yungor-ai/yungor-keydock-connect/internal/diagnostics"
)

func TestHTTPSProbeRecordsWhereTheTunnelFails(t *testing.T) {
	cases := []struct {
		name          string
		connectStatus int
		failedStage   string
	}{
		{"proxy rejected CONNECT", http.StatusBadGateway, "proxy.test_connect"},
		{"TLS failed after CONNECT", http.StatusOK, "proxy.test_tls"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const private = "private-connection-fixture"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodConnect {
					t.Errorf("expected a local CONNECT request, got %s", r.Method)
				}
				conn, buf, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				_, err = fmt.Fprintf(buf, "HTTP/1.1 %d %s\r\nContent-Length: 0\r\n\r\n", tc.connectStatus, private)
				if err == nil {
					err = buf.Flush()
				}
				if err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()

			dir := t.TempDir()
			out := filepath.Join(dir, "report.txt")
			log := diagnostics.New(dir)
			m := New(dir, "")
			m.SetDiagnostics(log)
			err := m.checkHTTPS(context.Background(), server.Listener.Addr().(*net.TCPAddr).Port, "https://"+private+".invalid", nil)
			if err == nil || err.Error() != "SS2022 代理未能连接到 HTTPS 测试服务" {
				t.Fatalf("unexpected UI result: %v", err)
			}
			if err := log.Export(out, diagnostics.State{}); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), private) {
				t.Fatal("probe hostname or raw CONNECT response leaked to diagnostics")
			}
			var localDial, failedTunnel, failedHTTPS, connectStatus bool
			for _, line := range strings.Split(string(data), "\n") {
				localDial = localDial || (strings.Contains(line, "[proxy.test_local_dial]") && strings.Contains(line, "成功"))
				failedTunnel = failedTunnel || (strings.Contains(line, "["+tc.failedStage+"]") && strings.Contains(line, "失败"))
				failedHTTPS = failedHTTPS || (strings.Contains(line, "[proxy.test_https]") && strings.Contains(line, "失败"))
				connectStatus = connectStatus || (strings.Contains(line, "[proxy.test_connect]") && strings.Contains(line, fmt.Sprintf("HTTP %d", tc.connectStatus)))
			}
			if !localDial || !failedTunnel || !failedHTTPS || !connectStatus {
				t.Fatal("missing CONNECT status or failure stage")
			}
		})
	}
}
