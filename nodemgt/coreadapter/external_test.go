package coreadapter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sagernet/sing-box/daemon"
	"golang.org/x/net/proxy"
)

func TestExternalProjectionPreservesOriginalAndAuthentication(t *testing.T) {
	for _, name := range []string{"xray", "sing-box"} {
		t.Run(name, func(t *testing.T) {
			in := InboundSpec{ID: "one", Core: name, Protocol: "socks", Listen: "127.0.0.1", Port: 12345, SettingsJSON: `{"stack":"ipv4"}`}
			u := UserSpec{ID: "u", UUID: "alice", Password: "secret", RateLimitBps: 123, DeviceLimit: 2, QuotaBytes: 1000, UsedBytes: 5, InboundIDs: []string{"one"}}
			before, _ := json.Marshal([]any{in, u})
			raw, w, n, err := externalConfig(name, []InboundSpec{in}, []UserSpec{u}, nil, nil, "dual", "127.0.0.1:10085")
			if err != nil || n != 1 || len(w) == 0 {
				t.Fatalf("projection n=%d warnings=%v err=%v", n, w, err)
			}
			var cfg map[string]any
			if err = json.Unmarshal(raw, &cfg); err != nil {
				t.Fatal(err)
			}
			item := cfg["inbounds"].([]any)[0].(map[string]any)
			if name == "xray" {
				if item["settings"].(map[string]any)["auth"] != "password" {
					t.Fatal("unauthenticated SOCKS")
				}
			} else if len(item["users"].([]any)) != 1 {
				t.Fatal("lost authentication")
			}
			after, _ := json.Marshal([]any{in, u})
			if string(before) != string(after) {
				t.Fatal("projection changed original configuration")
			}
			u.Disabled = true
			_, _, n, err = externalConfig(name, []InboundSpec{in}, []UserSpec{u}, nil, nil, "dual", "127.0.0.1:10085")
			if err != nil || n != 0 {
				t.Fatal("disabled user left an open inbound")
			}
			in.StreamJSON = `{"security":"unsupported"}`
			u.Disabled = false
			_, _, n, err = externalConfig(name, []InboundSpec{in}, []UserSpec{u}, nil, nil, "dual", "127.0.0.1:10085")
			if err != nil || n != 0 {
				t.Fatal("unsupported security became plaintext")
			}
		})
	}
}

func TestSingObserverReconnectAndFinalTotals(t *testing.T) {
	o := &singObserver{totals: map[string]int64{}, users: map[string]string{}, live: map[string]Presence{}, pending: map[string]int64{}}
	event := func(total int64, closed bool) *daemon.ConnectionEvents {
		at := int64(0)
		if closed {
			at = 1
		}
		return &daemon.ConnectionEvents{Reset_: true, Events: []*daemon.ConnectionEvent{{Id: "c", Connection: &daemon.Connection{User: "u", Source: "192.0.2.1:1234", UplinkTotal: total, ClosedAt: at}}}}
	}
	o.apply(event(10, false))
	o.apply(event(10, false))
	o.apply(&daemon.ConnectionEvents{Events: []*daemon.ConnectionEvent{{Id: "c", UplinkDelta: 5}}})
	o.apply(event(18, true))
	if o.pending["u"] != 18 {
		t.Fatalf("double counted reconnect/final event: %d", o.pending["u"])
	}
}

type switchTestCore struct {
	*Native
	fail    bool
	started bool
}

func (c *switchTestCore) Start(context.Context, []InboundSpec) error {
	c.started = true
	if c.fail {
		return fmt.Errorf("start failed")
	}
	return nil
}
func (c *switchTestCore) Stop() error { c.started = false; return nil }

func TestSwitchCarriesUsageAndNeverFallsBack(t *testing.T) {
	old := &switchTestCore{Native: newNative("xray", "old", true), started: true}
	old.quota.Configure("u", 0, 0)
	old.quota.Add("u", 42)
	s, err := NewSwitchable(old, filepath.Join(t.TempDir(), "usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	u := UserSpec{ID: "u", RateLimitBps: 50, DeviceLimit: 2}
	s.StageUsers([]UserSpec{u})
	next := &switchTestCore{Native: newNative("xray", "new", true), fail: true}
	persisted := false
	err = s.Switch(next, func() error { persisted = true; return nil })
	if err == nil || !persisted || old.started || s.Version() != "new" {
		t.Fatal("failed switch fell back or was not persisted")
	}
	if s.users[0].RateLimitBps != 50 || s.users[0].DeviceLimit != 2 {
		t.Fatal("lost complete user configuration")
	}
	if got := s.TakeSnapshots(); len(got) != 1 || got[0].Bytes != 42 {
		t.Fatalf("lost pending usage: %#v", got)
	}
	if s.AcknowledgeUsageItem("u", 12) != 12 {
		t.Fatal("carry ack failed")
	}
	restored, err := NewSwitchable(next, s.path)
	if err != nil {
		t.Fatal(err)
	}
	if got := restored.TakeSnapshots(); len(got) != 1 || got[0].Bytes != 30 {
		t.Fatalf("carry persistence failed: %#v", got)
	}
}

// Opt-in real CLI integration uses locally built, unmodified upstream binaries.
func TestOfficialExternalCLI(t *testing.T) {
	for _, name := range []string{"xray", "sing-box"} {
		t.Run(name, func(t *testing.T) {
			binary := os.Getenv("ENB_TEST_" + map[string]string{"xray": "XRAY", "sing-box": "SINGBOX"}[name])
			if binary == "" {
				t.Skip("set ENB_TEST_XRAY / ENB_TEST_SINGBOX for official CLI integration")
			}
			echo, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer echo.Close()
			go func() {
				for {
					c, e := echo.Accept()
					if e != nil {
						return
					}
					go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
				}
			}()
			p, err := reserveLoopbackPort()
			if err != nil {
				t.Fatal(err)
			}
			version := map[string]string{"xray": XrayVersion, "sing-box": SingBoxVersion}[name]
			c := NewExternal(name, version, binary, t.TempDir())
			defer c.Stop()
			in := InboundSpec{ID: "cli", Core: name, Protocol: "vless", Listen: "127.0.0.1", Port: p, StreamJSON: `{"network":"tcp","security":"none"}`}
			u := UserSpec{ID: "u", UUID: "11111111-1111-4111-8111-111111111111", InboundIDs: []string{"cli"}}
			c.StageUsers([]UserSpec{u})
			if err = c.Start(context.Background(), []InboundSpec{in}); err != nil {
				t.Fatal(err)
			}
			// A bundled client dials the standalone server, exercising the wire protocol.
			client := NewSingBox()
			defer client.Stop()
			cp, _ := reserveLoopbackPort()
			client.(interface {
				SetForwarding([]OutboundSpec, []RouteSpec)
			}).SetForwarding([]OutboundSpec{{Name: "external", Protocol: "vless", Enabled: true, SettingsJSON: fmt.Sprintf(`{"address":"127.0.0.1","port":%d,"uuid":"%s","transport":"tcp","security":"none"}`, p, u.UUID)}}, []RouteSpec{{Enabled: true, RuleJSON: `{"outbound_id":"external"}`}})
			client.ApplyUsers([]UserSpec{{ID: "client", UUID: "alice", Password: "pw", InboundIDs: []string{"local"}}})
			if err = client.Start(context.Background(), []InboundSpec{{ID: "local", Core: "sing-box", Protocol: "socks", Listen: "127.0.0.1", Port: cp}}); err != nil {
				t.Fatal(err)
			}
			d, _ := proxy.SOCKS5("tcp", fmt.Sprintf("127.0.0.1:%d", cp), &proxy.Auth{User: "alice", Password: "pw"}, &net.Dialer{Timeout: 3 * time.Second})
			conn, err := d.Dial("tcp", echo.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			_, err = conn.Write([]byte("hello"))
			if err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, 5)
			if _, err = io.ReadFull(conn, buf); err != nil {
				t.Fatal(err)
			}
			if string(buf) != "hello" {
				t.Fatal("bad echo")
			}
			conn.Close()
			deadline := time.Now().Add(4 * time.Second)
			for {
				rows := c.TakeSnapshots()
				if len(rows) > 0 && rows[0].Bytes >= 10 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("official API did not meter user: %#v", rows)
				}
				time.Sleep(50 * time.Millisecond)
			}
		})
	}
}
