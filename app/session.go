package main

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
)

// Published reports are immutable, so status snapshots can share them.
type firewallReport struct {
	Code, Program, Interface, Profile, OtherProfile, ID string
	Port, Index                                         int
}

// Only structured, locally defined messages reach the UI. Neither raw child
// output nor the FRP password is part of a snapshot.
type status struct {
	Firewall                             *firewallReport `json:",omitempty"`
	Speed                                *speedResult
	Running, Stopping, Mapped, Exchanged bool
	Ports                                map[int]portStatus
	FRP, Error                           string
	Paths, RTT                           int
	Lanes                                []laneStatus
	Received, Sent                       uint64
	Seconds                              int
	Events                               []string
}
type portStatus struct {
	Active int
	Error  string
}
type laneStatus struct {
	Number int
	State  string
	RTT    int
}
type laneSlot struct {
	active  *lane
	waiting string // empty for unoccupied server slots
}
type session struct {
	shareCtx                         context.Context
	sharePort                        int
	clientCtx                        context.Context
	cancelSpeed                      context.CancelFunc
	mu                               sync.Mutex
	ownerMu                          sync.Mutex
	state                            status
	lanes                            []laneSlot
	flows                            map[int]map[string]*flow
	first                            chan struct{}
	endpoint                         netip.AddrPort
	lastExchange, lastMapping, since time.Time
	signalAddr                       string
	signalConfig                     *tls.Config
	addListener                      func(string, mapping) (settings, error)
	lease                            string
	cancel                           context.CancelFunc
	done                             chan struct{}
	// Test seam for a host with a loopback UDP mapping, without router changes.
	discover func(context.Context, *quic.Transport, func(netip.AddrPort))
}

func makeSession() *session {
	return &session{
		state: status{Ports: make(map[int]portStatus)},
		flows: make(map[int]map[string]*flow),
		first: make(chan struct{}), done: make(chan struct{}),
	}
}
func (s *session) event(text string) {
	items := append(s.state.Events, time.Now().Format("15:04:05")+"  "+text)
	s.state.Events = items[max(0, len(items)-80):]
}
func (s *session) snapshot() status {
	if s == nil {
		return status{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.state
	if v.Speed != nil {
		cp := *v.Speed
		cp.Lanes = append([]speedLane(nil), cp.Lanes...)
		v.Speed = &cp
	}
	v.Ports = maps.Clone(v.Ports)
	v.Events = append([]string(nil), v.Events...)
	v.Mapped = v.Running && time.Since(s.lastMapping) < 45*time.Second
	v.Exchanged = v.Running && time.Since(s.lastExchange) < 45*time.Second
	var sum time.Duration
	for i, slot := range s.lanes {
		l := slot.active
		if l == nil {
			if slot.waiting != "" && v.Running {
				v.Lanes = append(v.Lanes, laneStatus{Number: i + 1, State: slot.waiting})
			}
			continue
		}
		stats := l.conn.ConnectionStats()
		v.Received += stats.BytesReceived
		v.Sent += stats.BytesSent
		row := laneStatus{Number: i + 1, State: "timeout"}
		if rtt, ok := l.latency(); ok {
			row.State = "healthy"
			row.RTT = int(rtt.Round(time.Millisecond).Milliseconds())
			sum += rtt
			v.Paths++
		}
		v.Lanes = append(v.Lanes, row)
	}
	if v.Paths > 0 {
		v.RTT = int((sum / time.Duration(v.Paths)).Round(time.Millisecond).Milliseconds())
		v.Seconds = int(time.Since(s.since).Seconds())
	}
	return v
}
func (s *session) track(l *lane, index int) int {
	if s == nil {
		return index
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if index < 0 {
		// B accepts connections independently of A's configured lane count.
		index = 0
		for index < len(s.lanes) && s.lanes[index].active != nil {
			index++
		}
		if index == len(s.lanes) {
			s.lanes = append(s.lanes, laneSlot{})
		}
	}
	if s.since.IsZero() {
		s.since = time.Now()
		s.event("QUIC 直连已建立，双向身份验证通过")
	}
	l.number = index + 1
	s.lanes[index].active = l
	return index
}
func (s *session) untrack(index int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := &s.lanes[index]
	st := slot.active.conn.ConnectionStats()
	s.state.Received += st.BytesReceived
	s.state.Sent += st.BytesSent
	slot.active = nil
	if slot.waiting != "" {
		slot.waiting = "reconnecting"
	}
	for _, other := range s.lanes {
		if other.active != nil {
			return
		}
	}
	s.since = time.Time{}
	if !s.state.Stopping {
		s.event("直连中断，等待重新连接")
	}
}
func (s *session) available(start int) []*lane {
	s.mu.Lock()
	defer s.mu.Unlock()
	lanes := make([]*lane, 0, len(s.lanes))
	for j := range s.lanes {
		l := s.lanes[(start+j)%len(s.lanes)].active
		if _, ok := l.latency(); ok {
			lanes = append(lanes, l)
		}
	}
	return lanes
}
func (s *session) serviceResult(port int, code byte) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.state.Ports[port]
	problem := ""
	switch code {
	case serviceOK:
	case serviceDenied:
		problem = "B 端未共享"
	default:
		problem = "服务不可用"
	}
	if v.Error != problem {
		v.Error = problem
		s.state.Ports[port] = v
		if problem == "" {
			problem = "已恢复"
		}
		s.event(fmt.Sprintf("端口 %d · %s", port, problem))
	}
}
func (s *session) leaseResult(ok bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	text := "未获得路由器端口映射，继续尝试 STUN"
	if ok {
		text = "路由器已分配 UDP 端口，将自动续租"
	}
	if s.lease != text {
		s.event(text)
		s.lease = text
	}
}
func (s *session) mapped() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.lastMapping) > 45*time.Second {
		s.event("已获取外部 UDP 地址，等待配对设备")
	}
	s.lastMapping = time.Now()
}
func (s *session) exchanged(ep netip.AddrPort) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.endpoint.IsValid() {
		close(s.first)
	}
	if s.endpoint != ep || time.Since(s.lastExchange) > 45*time.Second {
		s.event("已通过 STCP 和双向 TLS 交换直连地址")
	}
	s.lastExchange = time.Now()
	s.endpoint = ep
}
func (s *session) dial(ctx context.Context, tc *tls.Config) (*quic.Conn, error) {
	select {
	case <-s.first:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s.mu.Lock()
	ep := s.endpoint
	s.mu.Unlock()
	return quic.DialAddr(ctx, ep.String(), tc, config())
}

var frpStates = map[string]string{
	"connecting":  "正在连接 FRP 服务器",
	"login":       "FRP 登录成功",
	"ready":       "STCP 地址通道已就绪",
	"auth":        "FRP 认证失败，请检查 Token",
	"unreachable": "FRP 登录失败，请检查服务器和端口，正在重试",
	"conflict":    "STCP 启动失败，请检查配对码是否在另一台共享端使用",
	"restart":     "frpc 已退出，将自动重启",
}

func (s *session) setFRP(code string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.FRP == code || s.state.Stopping {
		return
	}
	s.state.FRP = code
	s.event(frpStates[code])
}

type frpLog struct {
	session *session
	buf     string
}

func (w *frpLog) Write(p []byte) (int, error) {
	w.buf += string(p)
	for {
		line, tail, ok := strings.Cut(w.buf, "\n")
		if !ok {
			break
		}
		w.buf = tail
		switch {
		case strings.Contains(line, "token in login"), strings.Contains(line, "authorization failed"):
			w.session.setFRP("auth")
		case strings.Contains(line, "connect to server error"):
			w.session.setFRP("unreachable")
		case strings.Contains(line, "login to server success"):
			w.session.setFRP("login")
		case strings.Contains(line, "start proxy success"), strings.Contains(line, "start visitor success"):
			w.session.setFRP("ready")
		case strings.Contains(line, "start error:"):
			w.session.setFRP("conflict")
		}
	}
	if len(w.buf) > 16384 {
		w.buf = ""
	}
	return len(p), nil
}

// frpc renders the quoted token only inside the child. The on-disk template
// and the process command line contain neither secret. Templates never
// interpolate untrusted strings as expressions.
func sidecarConfig(c settings, key pairKey, port int) (string, []string) {
	token, _ := json.Marshal(c.Token)
	env := []string{"PTUN_AUTH=" + string(token), "PTUN_KEY=" + hex.EncodeToString(key.derive("stcp-secret"))}
	header := fmt.Sprintf("serverAddr = %q\nserverPort = %d\nloginFailExit = false\nauth.method = \"token\"\nauth.token = {{ .Envs.PTUN_AUTH }}\nlog.disablePrintColor = true\ntransport.tls.enable = true\n", c.Host, c.Port)
	shared := "type = \"stcp\"\nsecretKey = \"{{ .Envs.PTUN_KEY }}\"\ntransport.useEncryption = true\n"
	if c.Role == "B" {
		return header + fmt.Sprintf("[[proxies]]\nname = %q\nlocalIP = \"127.0.0.1\"\nlocalPort = %d\n", key.name(), port) + shared, env
	}
	return header + fmt.Sprintf("[[visitors]]\nname = %q\nserverName = %q\nbindAddr = \"127.0.0.1\"\nbindPort = %d\n", key.name()+"-a", key.name(), port) + shared, env
}

func (s *session) withSignal(ctx context.Context, dir string, c settings, lookup func(context.Context) error) error {
	server := c.Role == "B"
	key, err := parsePair(c.Pair)
	if err != nil {
		return err
	}
	tc, err := key.tlsConfig(server)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(self), "frpc"+exeSuffix)); err != nil {
		return errors.New("未找到同目录的 frpc" + exeSuffix + "，请完整解压 ptun 压缩包")
	}
	// STCP listens only on loopback. A and B don't need matching local ports.
	l, err := net.Listen("tcp4", loopback(0))
	if err != nil {
		return err
	}
	port := l.Addr().(*net.TCPAddr).Port
	defer l.Close()
	tmpl, env := sidecarConfig(c, key, port)
	file, err := os.CreateTemp(dir, "signal-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(tmpl)
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	if server && s.discover == nil {
		if c.Router == "" {
			c.Router = gateway()
		}
		if c.Router == "" {
			s.leaseResult(false)
		}
	}
	l.Close()
	p := frpcProcess{env: env, session: s, lookupOnly: lookup != nil}
	if !server {
		s.mu.Lock()
		s.signalAddr, s.signalConfig = loopback(port), tc
		s.mu.Unlock()
	}
	if server {
		p.services = publishedServices(c.Services)
	}
	s.setFRP("connecting")
	return p.run(ctx, tc, server, file.Name(), port, func(ctx context.Context, store *endpointStore) error {
		if lookup != nil {
			return lookup(ctx)
		}
		if server {
			return serve(ctx, tc, c, store, s)
		}
		return client(ctx, tc, c, s)
	})
}

func (s *session) launch(dir string, c settings) {
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.state.Running = true
	if c.Role == "B" {
		s.shareCtx, s.sharePort = ctx, c.UDP
		s.event(fmt.Sprintf("共享 %d 个 TCP 服务，使用 UDP %d 直连", len(c.active()), c.UDP))
	} else {
		s.event(fmt.Sprintf("已配置 %d 路 QUIC", c.Lanes))
		for _, r := range c.active() {
			s.event(fmt.Sprintf("本地 TCP %d → B 端 TCP %d", r.Local, r.Target))
		}
	}
	go func() {
		defer close(s.done)
		defer cancel()
		err := s.withSignal(ctx, dir, c, nil)
		s.mu.Lock()
		defer s.mu.Unlock()
		if ctx.Err() == nil {
			if err == nil {
				err = errors.New("地址交换服务意外关闭")
			}
			s.state.Error = err.Error()
			s.event(s.state.Error)
		} else {
			s.event("已停止，端口和 frpc 子进程已释放")
		}
		s.state.Stopping = false
		s.state.Running = false
		s.state.FRP = ""
		s.state.Ports = nil
	}()
}
func (s *session) stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Running {
		s.state.Stopping = true
		s.cancel()
	}
}
