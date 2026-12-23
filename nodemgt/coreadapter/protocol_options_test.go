package coreadapter

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/sagernet/sing-box/option"
	"github.com/xtls/xray-core/infra/conf"
)

func TestAdvancedWSEarlyDataLiveIdentityFront(t *testing.T) {
	for _, tc := range []struct{ core, header string }{{"xray", "Sec-WebSocket-Protocol"}, {"sing-box", "X-Early"}} {
		t.Run(tc.core, func(t *testing.T) {
			echo := startEcho(t)
			defer echo.Close()
			var core Core
			if tc.core == "xray" {
				core = NewXray()
			} else {
				core = NewSingBox()
			}
			defer core.Stop()
			if err := core.ApplyUsers([]UserSpec{{ID: "alice", UUID: vlessAlice, Password: "test"}}); err != nil {
				t.Fatal(err)
			}
			port := freePort(t)
			settings := map[string]any{"ws_max_early_data": 2048, "ws_early_data_header_name": tc.header}
			if tc.core == "xray" {
				settings["ws_heartbeat_period"] = 1
			}
			encoded, _ := json.Marshal(settings)
			in := InboundSpec{ID: "ws", Core: tc.core, Protocol: "vless", Listen: "127.0.0.1", Port: port, SettingsJSON: string(encoded), StreamJSON: `{"network":"ws","wsSettings":{"path":"/edge?ed=2048&foo=bar"}}`}
			if err := core.Start(context.Background(), []InboundSpec{in}); err != nil {
				t.Fatal(err)
			}
			waitProxy(t, fmt.Sprintf("127.0.0.1:%d", port))
			id, err := parseUUIDBytes(vlessAlice)
			if err != nil {
				t.Fatal(err)
			}
			request, err := vlessConnectRequest(id, echo.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			headers := http.Header{}
			headers.Set(tc.header, base64.RawURLEncoding.EncodeToString(request))
			ws, _, err := websocket.DefaultDialer.Dial(fmt.Sprintf("ws://127.0.0.1:%d/edge?foo=bar", port), headers)
			if err != nil {
				t.Fatal(err)
			}
			defer ws.Close()
			ping := make(chan struct{}, 1)
			ws.SetPingHandler(func(string) error {
				select {
				case ping <- struct{}{}:
				default:
				}
				return nil
			})
			conn := newVLESSStreamConn(newWSConn(ws))
			defer conn.Close()
			if !echoConn(conn, []byte("early-data-live")) {
				t.Fatal("early data failed to authenticate/forward")
			}
			if tc.core != "xray" {
				return
			}
			_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
			go func() { _, _, _ = ws.ReadMessage() }()
			select {
			case <-ping:
			case <-time.After(3 * time.Second):
				t.Fatal("heartbeat not emitted")
			}
		})
	}
}

func TestAdvancedProtocolOutboundConfig(t *testing.T) {
	for _, tc := range []struct{ proto, raw string }{
		{"anytls", `{"address":"edge.example","port":443,"password":"test","security":"tls","idle_session_check_interval":"30s","idle_session_timeout":"2m","min_idle_session":0}`},
		{"tuic", `{"address":"edge.example","port":443,"uuid":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa","password":"test","security":"tls","congestion_control":"bbr","heartbeat":"10s","udp_relay_mode":"native","udp_over_stream":false}`},
	} {
		t.Run(tc.proto, func(t *testing.T) {
			item := singBoxProxyOutbound(OutboundSpec{Protocol: tc.proto, SettingsJSON: tc.raw}, "test", nil)
			if tc.proto == "anytls" {
				if item["min_idle_session"] != float64(0) || item["idle_session_timeout"] != "2m" {
					t.Fatal(item)
				}
			} else if item["congestion_control"] != "bbr" || item["udp_over_stream"] != false {
				t.Fatal(item)
			}
			raw, _ := json.Marshal(item)
			if tc.proto == "anytls" {
				var opts option.AnyTLSOutboundOptions
				if err := json.Unmarshal(raw, &opts); err != nil {
					t.Fatal(err)
				}
			} else {
				var opts option.TUICOutboundOptions
				if err := json.Unmarshal(raw, &opts); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestAdvancedWSConfigBothCores(t *testing.T) {
	raw := `{"address":"edge.example","port":443,"uuid":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa","transport":"ws","ws_path":"/edge?foo=bar&ed=1024","ws_host":"cdn.example","ws_headers":{"X-Test":"hello"},"ws_max_early_data":2048,"ws_heartbeat_period":0,"security":"tls","alpn":"http/1.1","tls_min_version":"1.2","tls_max_version":"1.3","tls_session_resumption":false}`
	xray := xrayOutboundItem(OutboundSpec{Protocol: "vless", SettingsJSON: raw}, "test")
	stream := xray["streamSettings"].(map[string]any)
	ws := stream["wsSettings"].(map[string]any)
	if ws["path"] != "/edge?ed=2048&foo=bar" || ws["heartbeatPeriod"] != float64(0) {
		t.Fatal(ws)
	}
	tlsMap := stream["tlsSettings"].(map[string]any)
	if tlsMap["minVersion"] != "1.2" || tlsMap["enableSessionResumption"] != false {
		t.Fatal(tlsMap)
	}
	encoded, _ := json.Marshal(stream)
	var cfg conf.StreamConfig
	if err := json.Unmarshal(encoded, &cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Build(); err != nil {
		t.Fatal(err)
	}
	sing := singBoxProxyOutbound(OutboundSpec{Protocol: "vless", SettingsJSON: raw}, "test", nil)
	transport := sing["transport"].(map[string]any)
	if transport["path"] != "/edge?foo=bar" || transport["max_early_data"] != float64(2048) || transport["early_data_header_name"] != "Sec-WebSocket-Protocol" {
		t.Fatal(transport)
	}
	headers := transport["headers"].(map[string]any)
	if headers["Host"] != "cdn.example" || headers["X-Test"] != "hello" {
		t.Fatal(headers)
	}
	encoded, _ = json.Marshal(transport)
	var opts option.V2RayTransportOptions
	if err := json.Unmarshal(encoded, &opts); err != nil {
		t.Fatal(err)
	}
	in := InboundSpec{SettingsJSON: raw, StreamJSON: `{"network":"ws","wsSettings":{"path":"/edge?ed=1024&foo=bar","host":"cdn.example","headers":{"X-Test":"hello"}}}`}
	transport = singBoxTransport(in)
	if transport["max_early_data"] != float64(2048) || transport["headers"].(map[string]any)["Host"] != "cdn.example" {
		t.Fatal(transport)
	}
	if _, ok := hopFromOutbound(OutboundSpec{Protocol: "vless", SettingsJSON: raw}); ok {
		t.Fatal("advanced options must not use minimal egress hop")
	}
}

func TestAdvancedSecurityFrontAndSingBoxReality(t *testing.T) {
	cert, key := testPEMs(t)
	in := InboundSpec{CertPEM: cert, KeyPEM: key, SettingsJSON: `{"tls_min_version":"1.3","tls_max_version":"1.3","tls_session_resumption":false,"tls_reject_unknown_sni":true}`}
	cfg := inboundServerTLS(in)
	if cfg.MinVersion != tls.VersionTLS13 || cfg.MaxVersion != tls.VersionTLS13 || !cfg.SessionTicketsDisabled {
		t.Fatal(cfg)
	}
	if _, err := cfg.GetConfigForClient(&tls.ClientHelloInfo{ServerName: "invalid.example"}); err == nil {
		t.Fatal("unknown SNI accepted")
	}
	if _, err := cfg.GetConfigForClient(&tls.ClientHelloInfo{ServerName: "localhost"}); err != nil {
		t.Fatal(err)
	}
	in.SettingsJSON = `{"reality_max_time_diff":30000}`
	in.StreamJSON = `{"network":"tcp","security":"reality","realitySettings":{"dest":"example.com:443","privateKey":"test","shortIds":["ab"],"serverNames":["example.com"]}}`
	singTLS := singBoxTLS(in)
	if singTLS["reality"].(map[string]any)["max_time_difference"] != "30s" {
		t.Fatal(singTLS)
	}
	item := map[string]any{}
	applySingBoxProtocolOptions(item, "tuic", optionMap(`{"congestion_control":"bbr","heartbeat":"10s","auth_timeout":"3s"}`), false)
	if item["auth_timeout"] != "3s" || item["heartbeat"] != "10s" {
		t.Fatal(item)
	}
	encoded, _ := json.Marshal(item)
	var opts option.TUICInboundOptions
	if err := json.Unmarshal(encoded, &opts); err != nil {
		t.Fatal(err)
	}
}

func TestWSExplicitZeroOverridesLegacyEarlyData(t *testing.T) {
	for _, raw := range []string{`{"ws_max_early_data":0}`, `{}`} {
		item := map[string]any{}
		applySingBoxWS(item, "/edge?ed=2048&foo=bar", "", nil, optionMap(raw))
		if item["path"] != "/edge?foo=bar" {
			t.Fatal(item)
		}
		if raw != `{}` && item["max_early_data"] != float64(0) {
			t.Fatal(item)
		}
	}
}

func TestAdvancedExternalSingBoxOptions(t *testing.T) {
	cert, key := testPEMs(t)
	users := []UserSpec{{ID: "alice", UUID: vlessAlice, Password: "test"}}
	for _, tc := range []struct{ proto, settings, key string }{
		{"anytls", `{"padding_scheme":"stop=8\n0=30-30"}`, "padding_scheme"},
		{"tuic", `{"congestion_control":"bbr","heartbeat":"10s","auth_timeout":"3s"}`, "auth_timeout"},
	} {
		t.Run(tc.proto, func(t *testing.T) {
			in := InboundSpec{ID: "advanced", Core: "sing-box", Protocol: tc.proto, Listen: "127.0.0.1", Port: 443, CertPEM: cert, KeyPEM: key, SettingsJSON: tc.settings, StreamJSON: `{"security":"tls","tlsSettings":{"serverName":"localhost"}}`}
			raw, _, count, err := externalConfig("sing-box", []InboundSpec{in}, users, nil, nil, "dual", "")
			if err != nil || count == 0 {
				t.Fatalf("%v %s", err, raw)
			}
			var root struct {
				Inbounds []map[string]any `json:"inbounds"`
			}
			if err := json.Unmarshal(raw, &root); err != nil {
				t.Fatal(err)
			}
			if root.Inbounds[0][tc.key] == nil {
				t.Fatal(string(raw))
			}
		})
	}
}
