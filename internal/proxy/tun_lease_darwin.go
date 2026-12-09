//go:build darwin && arm64

package proxy

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	// Distinct from every supported YAML subscription (a mapping).
	darwinSystemProxyPrefix  = "KeyDock-Set-System-Proxy/"
	darwinSystemProxyVersion = "2"
	tunReplyLimit            = 4096
	// Each lease request starts with the enrolled KeyDock server URL. It is a
	// validated HTTPS address, so this bounds only malformed callers.
	tunServerURLLimit = 2048
	tunStartLimit     = 30 * time.Second
	tunStopLimit      = 12 * time.Second
)

func systemProxyLeaseRequest(port, worker, core int) []byte {
	return fmt.Appendf(nil, "%s%s %d %d %d", darwinSystemProxyPrefix, darwinSystemProxyVersion, port, worker, core)
}

func parseSystemProxyLease(body []byte) (port, worker, core int, err error) {
	fields := strings.Fields(string(body))
	if len(fields) != 4 || fields[0] != darwinSystemProxyPrefix+darwinSystemProxyVersion {
		return 0, 0, 0, errors.New("网络后台服务无法识别系统代理会话，请使用新版 KeyDock Connect")
	}
	port, portErr := strconv.Atoi(fields[1])
	worker, workerErr := strconv.Atoi(fields[2])
	core, coreErr := strconv.Atoi(fields[3])
	if portErr != nil || workerErr != nil || coreErr != nil || port < 1 || port > 65535 || worker < 2 || core < 2 || worker == core {
		return 0, 0, 0, errors.New("本机代理会话参数无效")
	}
	return port, worker, core, nil
}

// One open connection owns the routes. The first reply acknowledges startup,
// and the second reports teardown. EOF also requests teardown.
type darwinTUNLease struct {
	conn *net.UnixConn
	done chan struct{}
	err  error // Written before done closes.
}

func readTUNFrame(r io.Reader, limit uint32) ([]byte, error) {
	var size uint32
	if err := binary.Read(r, binary.BigEndian, &size); err != nil {
		return nil, err
	}
	if size > limit {
		return nil, errors.New("网络服务消息超出大小限制")
	}
	body := make([]byte, size)
	_, err := io.ReadFull(r, body)
	return body, err
}

func writeTUNFrame(w io.Writer, body []byte) error {
	if err := binary.Write(w, binary.BigEndian, uint32(len(body))); err != nil {
		return err
	}
	if len(body) == 0 {
		return nil
	}
	_, err := w.Write(body)
	return err
}

func readTUNReply(r io.Reader) error {
	body, err := readTUNFrame(r, tunReplyLimit)
	if err != nil {
		return errors.New("KeyDock 网络后台服务的连接已中断")
	}
	if len(body) != 0 {
		return errors.New(string(body))
	}
	return nil
}

func openDarwinTUN(ctx context.Context, body []byte, serverURL string) (_ *darwinTUNLease, result error) {
	if len(body) == 0 || len(body) > profileLimit || len(serverURL) > tunServerURLLimit {
		return nil, errors.New("网络服务请求为空或超出大小限制")
	}
	ctx, cancel := context.WithTimeout(ctx, tunStartLimit)
	defer cancel()
	conn, err := requestDarwinTUNChannel()
	if err != nil {
		return nil, err
	}
	defer func() {
		if result != nil {
			_ = conn.Close()
		}
	}()
	interrupt := context.AfterFunc(ctx, func() { _ = conn.Close() })
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	if err = readTUNReply(conn); err != nil {
		return nil, err
	}
	if err = writeTUNFrame(conn, []byte(serverURL)); err != nil {
		return nil, errors.New("无法向 KeyDock 网络后台服务发送请求")
	}
	if err = writeTUNFrame(conn, body); err != nil {
		return nil, errors.New("无法向 KeyDock 网络后台服务发送请求")
	}
	if err = readTUNReply(conn); err != nil {
		return nil, err
	}
	interrupt()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	lease := &darwinTUNLease{conn: conn, done: make(chan struct{})}
	go func() {
		defer close(lease.done)
		defer conn.Close()
		lease.err = readTUNReply(conn)
	}()
	return lease, nil
}

func (l *darwinTUNLease) stop() error {
	defer l.conn.Close()
	// A half-close requests shutdown without losing the final route report.
	_ = l.conn.CloseWrite()
	timer := time.NewTimer(tunStopLimit)
	defer timer.Stop()
	select {
	case <-l.done:
		return l.err
	case <-timer.C:
		return errors.New("KeyDock 网络后台服务未能及时确认网络设置已恢复")
	}
}
