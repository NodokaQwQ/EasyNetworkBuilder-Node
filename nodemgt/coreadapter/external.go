package coreadapter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/blang/semver"
	xstats "github.com/xtls/xray-core/app/stats/command"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type External struct {
	mu                                     sync.Mutex
	name, version, binary, dir, api, stack string
	users                                  []UserSpec
	ins                                    []InboundSpec
	outs                                   []OutboundSpec
	routes                                 []RouteSpec
	cmd                                    *exec.Cmd
	done                                   chan struct{}
	raw                                    []byte
	warnings                               []string
	lastError                              string
	statsError                             string
	usage                                  map[string]int64
	counters                               map[string]int64
	conn                                   *grpc.ClientConn
	secret                                 string
	observer                               *singObserver
}

func NewExternal(name, version, binary, dir string) *External {
	return &External{name: name, version: version, binary: binary, dir: dir, usage: map[string]int64{}, counters: map[string]int64{}}
}
func (e *External) Name() string    { return e.name }
func (e *External) Version() string { return e.version }
func (e *External) Linked() bool    { return true }
func (e *External) SetForwarding(o []OutboundSpec, r []RouteSpec) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.outs = append([]OutboundSpec(nil), o...)
	e.routes = append([]RouteSpec(nil), r...)
}
func (e *External) SetDialStack(s string) { e.mu.Lock(); defer e.mu.Unlock(); e.stack = s }
func (e *External) StageUsers(u []UserSpec) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.users = append([]UserSpec(nil), u...)
}
func (e *External) ApplyUsers(u []UserSpec) error {
	e.StageUsers(u)
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.startLocked()
}
func (e *External) Start(_ context.Context, in []InboundSpec) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ins = append([]InboundSpec(nil), in...)
	return e.startLocked()
}
func (e *External) LiveInbounds() bool { e.mu.Lock(); defer e.mu.Unlock(); return e.liveLocked() }
func (e *External) liveLocked() bool {
	if e.cmd == nil {
		return false
	}
	select {
	case <-e.done:
		return false
	default:
		return true
	}
}
func (e *External) Warnings() ([]string, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	err := e.lastError
	if err == "" {
		err = e.statsError
	}
	if e.cmd != nil && !e.liveLocked() {
		err = "upstream core exited; proxy stopped"
	}
	return append([]string(nil), e.warnings...), err
}

func (e *External) prepareLocked() ([]byte, int, error) {
	if e.api == "" {
		p, err := reserveLoopbackPort()
		if err != nil {
			return nil, 0, err
		}
		e.api = fmt.Sprintf("127.0.0.1:%d", p)
	}
	raw, w, n, err := externalConfig(e.name, e.ins, e.users, e.outs, e.routes, e.stack, e.api)
	e.warnings = w
	if err != nil {
		return nil, 0, err
	}
	if e.name == "sing-box" {
		v, er := semver.ParseTolerant(strings.TrimPrefix(e.version, "v"))
		if er == nil && v.GTE(semver.MustParse("1.14.0")) {
			if e.secret == "" {
				var err error
				e.secret, err = randomHex16()
				if err != nil {
					return nil, 0, err
				}
			}
			var cfg map[string]any
			_ = json.Unmarshal(raw, &cfg)
			var port int
			_, _ = fmt.Sscanf(strings.TrimPrefix(e.api, "127.0.0.1:"), "%d", &port)
			cfg["services"] = []map[string]any{{"type": "api", "listen": "127.0.0.1", "listen_port": port, "secret": e.secret}}
			raw, err = json.Marshal(cfg)
		} else {
			e.warnings = append(e.warnings, "traffic/presence: native API requires sing-box >=1.14; new usage cannot be metered on this version")
		}
	}
	return raw, n, err
}

// Preflight does not bind public ports or stop the previous backend.
func (e *External) Preflight(in []InboundSpec, u []UserSpec, o []OutboundSpec, r []RouteSpec, s string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ins = in
	e.users = u
	e.outs = o
	e.routes = r
	e.stack = s
	raw, _, err := e.prepareLocked()
	if err != nil {
		return err
	}
	return e.checkLocked(raw)
}
func (e *External) checkLocked(raw []byte) error {
	if err := os.MkdirAll(e.dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(e.dir, ".check-*.json")
	if err != nil {
		return err
	}
	p := f.Name()
	defer os.Remove(p)
	_, err = f.Write(raw)
	ce := f.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	args := []string{"check", "-c", p}
	if e.name == "xray" {
		args = []string{"run", "-test", "-config", p}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, e.binary, args...)
	cmd.Dir = e.dir
	configureCoreProcess(cmd)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s configuration check failed; original configuration retained", e.name)
	}
	return nil
}
func (e *External) startLocked() (err error) {
	// Failed user/config updates must not keep revoked credentials active.
	defer func() {
		if err != nil {
			e.lastError = err.Error()
			e.stopLocked()
		}
	}()
	raw, n, err := e.prepareLocked()
	if err != nil {
		return err
	}
	if string(raw) == string(e.raw) && e.liveLocked() {
		return nil
	}
	if err = e.checkLocked(raw); err != nil {
		e.lastError = err.Error()
		return err
	}
	e.collectLocked()
	e.stopLocked()
	if n == 0 {
		e.raw = raw
		e.lastError = ""
		return nil
	}
	p := filepath.Join(e.dir, "running.json")
	if err = os.WriteFile(p, raw, 0600); err != nil {
		return err
	}
	args := []string{"run", "-c", p}
	if e.name == "xray" {
		args = []string{"run", "-config", p}
	}
	cmd := exec.Command(e.binary, args...)
	cmd.Dir = e.dir
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	configureCoreProcess(cmd)
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("could not start official core")
	}
	e.cmd = cmd
	e.done = make(chan struct{})
	done := e.done
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
		e.lastError = "upstream core exited during startup"
		return fmt.Errorf("%s", e.lastError)
	case <-time.After(700 * time.Millisecond):
	}
	e.raw = raw
	e.lastError = ""
	e.statsError = ""
	e.counters = map[string]int64{}
	if e.name == "xray" || e.secret != "" {
		e.conn, _ = grpc.NewClient(e.api, grpc.WithTransportCredentials(insecure.NewCredentials()))
	}
	if err = e.connectAPI(); err != nil {
		e.lastError = err.Error()
		e.stopLocked()
		return err
	}
	return nil
}
func (e *External) stopLocked() {
	if e.observer != nil {
		e.observer.cancel()
		<-e.observer.done
		e.drainObserverLocked()
		e.observer = nil
	}
	if e.conn != nil {
		_ = e.conn.Close()
		e.conn = nil
	}
	if e.cmd == nil {
		return
	}
	if e.liveLocked() {
		_ = e.cmd.Process.Signal(os.Interrupt)
		select {
		case <-e.done:
		case <-time.After(4 * time.Second):
			_ = e.cmd.Process.Kill()
			<-e.done
		}
	}
	e.cmd = nil
}
func (e *External) Stop() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.collectLocked()
	e.stopLocked()
	return nil
}
func (e *External) CloseUserSessions(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.users = markDenied(e.users, id)
	if err := e.startLocked(); err != nil {
		e.stopLocked()
		return err
	}
	return nil
}
func (e *External) ClearUserIPs(string) {}
func (e *External) Presence() []Presence {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.observer == nil {
		return nil
	}
	e.observer.mu.Lock()
	defer e.observer.mu.Unlock()
	out := []Presence{}
	for _, p := range e.observer.live {
		out = append(out, p)
	}
	return out
}
func (e *External) drainObserverLocked() {
	if e.observer == nil {
		return
	}
	e.observer.mu.Lock()
	defer e.observer.mu.Unlock()
	for id, b := range e.observer.pending {
		e.usage[id] += b
		delete(e.observer.pending, id)
	}
	e.statsError = e.observer.err
}
func (e *External) collectLocked() {
	if e.name == "sing-box" {
		e.drainObserverLocked()
		return
	}
	if e.conn == nil || !e.liveLocked() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := xstats.NewStatsServiceClient(e.conn).QueryStats(ctx, &xstats.QueryStatsRequest{Pattern: "user>>>"})
	if err != nil {
		e.statsError = "upstream statistics API unavailable; quota enforcement degraded"
		return
	}
	e.statsError = ""
	for _, s := range resp.Stat {
		p := strings.Split(s.Name, ">>>")
		if len(p) != 4 || p[0] != "user" || p[2] != "traffic" {
			continue
		}
		if s.Value > e.counters[s.Name] {
			e.usage[p[1]] += s.Value - e.counters[s.Name]
		}
		e.counters[s.Name] = s.Value
	}
}
func (e *External) TakeSnapshots() []Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.collectLocked()
	out := []Snapshot{}
	for id, b := range e.usage {
		if b > 0 {
			out = append(out, Snapshot{UserID: id, Bytes: b})
		}
	}
	return out
}
func (e *External) AcknowledgeUsage() {}
func (e *External) AcknowledgeUsageItem(id string, n int64) int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if n <= 0 {
		return 0
	}
	if n > e.usage[id] {
		n = e.usage[id]
	}
	e.usage[id] -= n
	return n
}
