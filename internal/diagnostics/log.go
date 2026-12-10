// Package diagnostics records fixed event names and typed outcomes for local support exports.
package diagnostics

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yungor-ai/yungor-keydock-connect/internal/atomicfile"
)

const (
	historyName = "diagnostics-history.json"
	maxEvents   = 200
	maxHistory  = 128 << 10
)

type Event struct {
	Time        time.Time `json:"time"`
	Stage       string    `json:"stage"`
	Outcome     string    `json:"outcome"`
	DurationMS  int64     `json:"duration_ms"`
	ErrorClass  string    `json:"error_class,omitempty"`
	HTTPStatus  int       `json:"http_status,omitempty"`
	SystemError uint64    `json:"system_error,omitempty"`
	ProxyMode   string    `json:"proxy_mode,omitempty"`
}

type State struct {
	Paired                    bool
	CodexConfigured           bool
	SubscriptionAssigned      bool
	ProxyMode                 string
	SubscriptionCheckedAt     time.Time
	SubscriptionUpdatedAt     time.Time
	SubscriptionRefreshFailed bool
	WindowsTUN                []string
}

type Log struct {
	mu     sync.Mutex
	path   string
	events []Event
}

func New(stateDir string) *Log {
	l := &Log{path: filepath.Join(stateDir, historyName), events: make([]Event, 0, maxEvents)}
	file, err := os.Open(l.path)
	if err != nil {
		return l
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxHistory+1))
	if err != nil || len(raw) > maxHistory {
		return l
	}
	var saved []Event
	if json.Unmarshal(raw, &saved) != nil {
		return l
	}
	for _, event := range saved {
		if stageLabels[event.Stage] == "" || outcomeLabels[event.Outcome] == "" || event.Time.IsZero() || event.DurationMS < 0 {
			continue
		}
		event.Time = event.Time.UTC()
		if !validErrorClass(event.ErrorClass) {
			event.ErrorClass = ""
		}
		event.HTTPStatus = validHTTPStatus(event.HTTPStatus)
		event.SystemError = validSystemError(event.SystemError)
		event.ProxyMode = eventProxyMode(event.Stage, event.ProxyMode)
		l.append(event)
	}
	return l
}

// Record retains the event in memory even if local history is temporarily unwritable.
// The error is classified by type. Its text, request URL and response contents are never read.
func (l *Log) Record(stage, outcome string, elapsed time.Duration, err error, httpStatus int) {
	l.record(stage, outcome, elapsed, err, httpStatus, "")
}

func (l *Log) record(stage, outcome string, elapsed time.Duration, err error, httpStatus int, mode string) {
	if l == nil || stageLabels[stage] == "" || outcomeLabels[outcome] == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	var status interface{ HTTPStatus() int }
	if httpStatus == 0 && errors.As(err, &status) {
		httpStatus = status.HTTPStatus()
	}
	var errno syscall.Errno
	errors.As(err, &errno)
	l.append(Event{Time: time.Now().UTC(), Stage: stage, Outcome: outcome, DurationMS: max(0, elapsed.Milliseconds()),
		ErrorClass: errorClass(err), HTTPStatus: validHTTPStatus(httpStatus), SystemError: validSystemError(uint64(errno)), ProxyMode: eventProxyMode(stage, mode)})
	if data, err := json.Marshal(l.events); err == nil {
		_ = write(l.path, data)
	}
}

func (l *Log) RecordResult(stage string, started time.Time, err error) {
	l.RecordProxyResult(stage, started, "", err)
}

// RecordProxyResult adds the requested or previously active mode to a proxy toggle.
func (l *Log) RecordProxyResult(stage string, started time.Time, mode string, err error) {
	outcome := "ok"
	if err != nil {
		outcome = "failed"
	}
	l.record(stage, outcome, time.Since(started), err, 0, mode)
}

func (l *Log) append(event Event) {
	if len(l.events) == maxEvents {
		copy(l.events, l.events[1:])
		l.events = l.events[:maxEvents-1]
	}
	l.events = append(l.events, event)
}

func (l *Log) Export(path string, state State) error {
	l.mu.Lock()
	events := append([]Event{}, l.events...)
	l.mu.Unlock()
	return write(path, []byte(renderReport(state, events, time.Now())))
}

func write(path string, data []byte) error {
	return atomicfile.Write(path, data, 0600)
}

func validHTTPStatus(value int) int {
	if value >= 100 && value <= 599 {
		return value
	}
	return 0
}

func validSystemError(value uint64) uint64 {
	if value <= math.MaxUint32 {
		return value
	}
	return 0
}

func validErrorClass(value string) bool {
	return value == "" || errorDetails[value].label != ""
}

func eventProxyMode(stage, mode string) string {
	if (stage == "proxy.enable" || stage == "proxy.disable") && proxyModeLabels[mode] != "" {
		return mode
	}
	return ""
}

func errorClass(err error) string {
	var dns *net.DNSError
	var verification *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var header tls.RecordHeaderError
	var alert tls.AlertError
	var network net.Error
	var classified interface{ DiagnosticClass() string }
	var class string
	if errors.As(err, &classified) {
		class = classified.DiagnosticClass()
		if !validErrorClass(class) {
			class = ""
		}
	}
	if strings.HasPrefix(class, "tun_") {
		return class
	}
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &verification), errors.As(err, &authority), errors.As(err, &hostname), errors.As(err, &invalid):
		return "tls_certificate"
	case errors.As(err, &header), errors.As(err, &alert):
		return "tls_protocol"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection_refused"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.ECONNABORTED):
		return "connection_reset"
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return "network_unreachable"
	case errors.Is(err, os.ErrPermission):
		return "permission"
	case errors.Is(err, os.ErrNotExist):
		return "missing_file"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "eof"
	case errors.As(err, &network) && network.Timeout():
		return "timeout"
	}
	if kind := platformNetworkError(err); kind != "" {
		return kind
	}
	if class != "" {
		return class
	}
	return "other"
}
