package coreadapter

import (
	"encoding/json"
	"testing"

	"github.com/xtls/xray-core/infra/conf"
)

func TestXrayOutboundXHTTPExtraBuilds(t *testing.T) {
	row := OutboundSpec{Protocol: "vless", SettingsJSON: `{"address":"cdn.example","port":443,"uuid":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa","transport":"xhttp","security":"tls","http_path":"/edge","http_host":"origin.example","http_mode":"packet-up","xhttp_extra":{"xPaddingBytes":"200-800","xPaddingObfsMode":true,"xPaddingPlacement":"cookie","xPaddingMethod":"tokenish","noGRPCHeader":false,"headers":{"User-Agent":"custom"},"xmux":{"maxConnections":"3-5"}}}`}
	item := xrayOutboundItem(row, "edge")
	stream := item["streamSettings"].(map[string]any)
	xhttp := stream["xhttpSettings"].(map[string]any)
	if xhttp["path"] != "/edge" || xhttp["host"] != "origin.example" || xhttp["mode"] != "packet-up" {
		t.Fatalf("xhttp: %+v", xhttp)
	}
	extra := xhttp["extra"].(map[string]any)
	if extra["xPaddingBytes"] != "200-800" || extra["xPaddingObfsMode"] != true {
		t.Fatalf("extra lost: %+v", extra)
	}
	raw, _ := json.Marshal(stream)
	var cfg conf.StreamConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Build(); err != nil {
		t.Fatalf("Xray rejected settings: %v", err)
	}
}

func TestXrayOutboundHTTPDefaultsAndLegacyFields(t *testing.T) {
	for _, transport := range []string{"xhttp", "httpupgrade"} {
		for _, legacy := range []bool{false, true} {
			s := map[string]any{"transport": transport}
			if legacy {
				s["ws_path"], s["ws_host"] = "/legacy", "legacy.example"
			}
			raw, _ := json.Marshal(s)
			item := xrayOutboundItem(OutboundSpec{Protocol: "vless", SettingsJSON: string(raw)}, "edge")
			settings := item["streamSettings"].(map[string]any)[transport+"Settings"].(map[string]any)
			path := "/"
			if legacy {
				path = "/legacy"
			}
			if settings["path"] != path || settings["extra"] != nil {
				t.Fatalf("defaults: %+v", settings)
			}
		}
	}
}
