package coreadapter

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func optionMap(raw string) map[string]any {
	var m map[string]any
	_ = json.Unmarshal([]byte(raw), &m)
	return m
}

func copyOptionKeys(dst, src map[string]any, keys ...string) {
	for _, k := range keys {
		if v, ok := src[k]; ok && v != nil && v != "" {
			dst[k] = v
		}
	}
}

func applySingBoxProtocolOptions(item map[string]any, proto string, settings map[string]any, outbound bool) {
	if proto == "tuic" {
		copyOptionKeys(item, settings, "congestion_control", "heartbeat")
		if outbound {
			copyOptionKeys(item, settings, "udp_relay_mode", "udp_over_stream")
		} else {
			copyOptionKeys(item, settings, "auth_timeout")
		}
	}
	if proto == "anytls" && outbound {
		copyOptionKeys(item, settings, "idle_session_check_interval", "idle_session_timeout", "min_idle_session")
	}
}

func wsPathOptions(path string, settings map[string]any) (string, any, string) {
	if path == "" {
		path = "/"
	}
	u, err := url.Parse(path)
	var size any
	if err == nil {
		q := u.Query()
		if ed := q.Get("ed"); ed != "" {
			if n, e := strconv.Atoi(ed); e == nil && n >= 0 {
				size = n
			}
			q.Del("ed")
			u.RawQuery = q.Encode()
			path = u.String()
		}
	}
	if v, ok := settings["ws_max_early_data"]; ok && v != nil {
		size = v
	}
	header, _ := settings["ws_early_data_header_name"].(string)
	// Match Xray's legacy ?ed= semantics when migrating to sing-box.
	if size != nil && header == "" {
		header = "Sec-WebSocket-Protocol"
	}
	return path, size, header
}

func applySingBoxWS(item map[string]any, path, host string, headers map[string]any, settings map[string]any) {
	path, size, header := wsPathOptions(path, settings)
	item["path"] = path
	merged := map[string]any{}
	for k, v := range headers {
		merged[k] = v
	}
	if h, ok := settings["ws_headers"].(map[string]any); ok {
		for k, v := range h {
			merged[k] = v
		}
	}
	if host != "" {
		merged["Host"] = host
	}
	if len(merged) > 0 {
		item["headers"] = merged
	}
	if size != nil {
		item["max_early_data"] = size
	}
	if header != "" {
		item["early_data_header_name"] = header
	}
}

func applyXrayOutboundOptions(stream map[string]any, settings map[string]any) {
	if tls, ok := stream["tlsSettings"].(map[string]any); ok {
		if alpn, _ := settings["alpn"].(string); alpn != "" {
			var protocols []string
			for _, p := range strings.Split(alpn, ",") {
				if p = strings.TrimSpace(p); p != "" {
					protocols = append(protocols, p)
				}
			}
			tls["alpn"] = protocols
		}
		for src, dst := range map[string]string{"tls_min_version": "minVersion", "tls_max_version": "maxVersion", "tls_session_resumption": "enableSessionResumption"} {
			if v, ok := settings[src]; ok && v != nil && v != "" {
				tls[dst] = v
			}
		}
	}
	if ws, ok := stream["wsSettings"].(map[string]any); ok {
		path, _ := ws["path"].(string)
		path, size, _ := wsPathOptions(path, settings)
		if size != nil {
			if u, err := url.Parse(path); err == nil {
				q := u.Query()
				q.Set("ed", strconv.Itoa(jsonPort(size)))
				u.RawQuery = q.Encode()
				path = u.String()
			}
		}
		ws["path"] = path
		if h, ok := settings["ws_headers"]; ok {
			ws["headers"] = h
		}
		if v, ok := settings["ws_heartbeat_period"]; ok && v != nil {
			ws["heartbeatPeriod"] = v
		}
	}
}

func applySingBoxSecurity(tls, settings map[string]any, inbound bool) {
	for src, dst := range map[string]string{"tls_min_version": "min_version", "tls_max_version": "max_version"} {
		if v, ok := settings[src]; ok && v != "" {
			tls[dst] = v
		}
	}
	if inbound {
		if r, ok := tls["reality"].(map[string]any); ok {
			if ms, ok := settings["reality_max_time_diff"].(float64); ok {
				r["max_time_difference"] = (time.Duration(ms) * time.Millisecond).String()
			}
		}
	}
}

// Keep header conversion in one place for linked and external cores.
func wsInboundSettings(in InboundSpec) map[string]any { return optionMap(in.SettingsJSON) }
