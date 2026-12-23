package coreadapter

import (
	"encoding/json"
	"fmt"
	"strings"
)

// externalConfig deliberately builds public native inbounds, not ENB policy
// fronts. Original specs are never mutated or persisted from this projection.
func externalConfig(name string, inbounds []InboundSpec, users []UserSpec, outs []OutboundSpec, routes []RouteSpec, stack string, api string) ([]byte, []string, int, error) {
	var items []map[string]any
	warnings := []string{"rate_limit_bps: saved, not enforced in upstream mode", "device_limit: saved, not enforced in upstream mode", "quota: asynchronous/statistics-dependent; not a hard byte limit", "user changes: native process restart; active connections will disconnect"}
	listenTags := map[string][]string{}
	users = mergeInboundAccountUsers(users, inbounds)
	for _, in := range coreInbounds(name, inbounds) {
		proto := strings.ToLower(in.Protocol)
		granted := usersForInbound(users, in.ID)
		if len(granted) == 0 {
			warnings = append(warnings, in.ID+": no active authenticated users; inbound stopped")
			continue
		}
		// Never turn an unknown transport/security into plaintext TCP.
		var stream map[string]any
		if strings.TrimSpace(in.StreamJSON) != "" {
			if err := json.Unmarshal([]byte(in.StreamJSON), &stream); err != nil {
				return nil, nil, 0, fmt.Errorf("invalid inbound stream configuration")
			}
		}
		network, _ := stream["network"].(string)
		security, _ := stream["security"].(string)
		if proto == "socks" || proto == "http" || proto == "mixed" {
			warnings = append(warnings, in.ID+": native account traffic may not expose ENB user IDs; per-user accounting unavailable")
		}
		if security != "" && security != "none" && security != "tls" && security != "reality" {
			warnings = append(warnings, in.ID+": unsupported security; inbound stopped")
			continue
		}
		if security == "tls" && (in.CertPEM == "" || in.KeyPEM == "") {
			warnings = append(warnings, in.ID+": missing certificate; inbound stopped")
			continue
		}
		if name == "sing-box" && network != "" && network != "tcp" && network != "raw" && network != "ws" && network != "websocket" && network != "grpc" && network != "httpupgrade" && network != "quic" {
			warnings = append(warnings, in.ID+": unsupported transport; inbound stopped")
			continue
		}
		item := map[string]any{}
		if name == "xray" {
			item = map[string]any{"tag": in.ID, "listen": in.Listen, "port": in.Port, "protocol": proto}
			var clients []map[string]string
			switch proto {
			case "vless", "vmess":
				for _, u := range granted {
					if id := vlessUUID(u); id != "" {
						c := map[string]string{"id": id, "email": u.ID}
						if proto == "vless" && inboundAllowsVLESSFlow(in) {
							flow := inboundFlow(in)
							if flow == "" {
								flow = u.Flow
							}
							if flow != "" {
								c["flow"] = flow
							}
						}
						clients = append(clients, c)
					}
				}
				if len(clients) == 0 {
					continue
				}
				settings := map[string]any{"clients": clients}
				if proto == "vless" {
					settings["decryption"] = "none"
				}
				item["settings"] = settings
			case "trojan":
				for _, u := range granted {
					if p, ok := ssUserPassword(u); ok {
						clients = append(clients, map[string]string{"password": p, "email": u.ID})
					}
				}
				if len(clients) == 0 {
					continue
				}
				item["settings"] = map[string]any{"clients": clients}
			case "shadowsocks":
				_, settings, ok := ssXrayClients(in, granted)
				if !ok {
					continue
				}
				item["settings"] = settings
			case "http", "socks":
				var accounts []map[string]string
				for _, u := range granted {
					accounts = append(accounts, proxyAccounts(u)...)
				}
				if len(accounts) == 0 {
					continue
				}
				item["settings"] = map[string]any{"accounts": accounts}
				if proto == "socks" {
					item["settings"] = map[string]any{"auth": "password", "accounts": accounts, "udp": true}
				}
			default:
				warnings = append(warnings, in.ID+": unsupported protocol; inbound stopped")
				continue
			}
			if s := xrayStreamSettings(in); s != nil {
				item["streamSettings"] = s
			}
			if s := xraySniffing(in); s != nil {
				item["sniffing"] = s
			}
		} else {
			item = map[string]any{"type": proto, "tag": in.ID, "listen": in.Listen, "listen_port": in.Port}
			if tls := singBoxTLS(in); tls != nil {
				item["tls"] = tls
			}
			if t := singBoxTransport(in); t != nil {
				item["transport"] = t
			}
			var entries []map[string]string
			switch proto {
			case "vless", "vmess":
				for _, u := range granted {
					if id := vlessUUID(u); id != "" {
						c := map[string]string{"uuid": id, "name": u.ID}
						if proto == "vless" && inboundAllowsVLESSFlow(in) {
							flow := inboundFlow(in)
							if flow == "" {
								flow = u.Flow
							}
							if flow = singBoxNormalizeFlow(flow); flow != "" {
								c["flow"] = flow
							}
						}
						entries = append(entries, c)
					}
				}
			case "trojan", "hysteria2", "anytls":
				for _, u := range granted {
					if p, ok := ssUserPassword(u); ok {
						entries = append(entries, map[string]string{"name": u.ID, "password": p})
					}
				}
			case "tuic":
				for _, u := range granted {
					if p, ok := ssUserPassword(u); ok && vlessUUID(u) != "" {
						entries = append(entries, map[string]string{"name": u.ID, "uuid": vlessUUID(u), "password": p})
					}
				}
			case "http", "socks", "mixed":
				for _, u := range granted {
					entries = append(entries, proxyAuthUsers(u)...)
				}
			case "shadowsocks":
				s, ok := ssSingBoxInbound(in, granted)
				if !ok {
					continue
				}
				for k, v := range s {
					item[k] = v
				}
			default:
				warnings = append(warnings, in.ID+": unsupported protocol; inbound stopped")
				continue
			}
			if proto != "shadowsocks" {
				if len(entries) == 0 {
					continue
				}
				item["users"] = entries
			}
			if proto == "anytls" {
				if s := settingString(in.SettingsJSON, "padding_scheme"); s != "" {
					item["padding_scheme"] = splitPaddingScheme(s)
				}
			}
			applySingBoxUDPFragment(item, in)
			applySingBoxProtocolOptions(item, proto, optionMap(in.SettingsJSON), false)
		}
		hosts := publicListenHostsForProtocol(FrontListenHosts(inboundStack(in), in.Listen), inboundListensTCP(in), inboundListensUDP(in))
		if name == "xray" {
			network := "tcp"
			if !inboundListensTCP(in) {
				network = "udp"
			}
			hosts = publicCoreListenHosts(FrontListenHosts(inboundStack(in), in.Listen), network)
		}
		for i, h := range hosts {
			cloned := cloneAnyMap(item)
			tag := in.ID
			if i > 0 {
				tag = fmt.Sprintf("%s-%d", tag, i)
			}
			cloned["tag"] = tag
			cloned["listen"] = h
			items = append(items, cloned)
			listenTags[in.ID] = append(listenTags[in.ID], tag)
		}
	}
	var cfg map[string]any
	if name == "xray" {
		obs := xrayOutbounds(outs)
		applyXrayDialStack(obs, stack)
		cfg = map[string]any{"log": map[string]any{"loglevel": "error"}, "inbounds": items, "outbounds": obs, "stats": map[string]any{}, "api": map[string]any{"tag": "enb-api", "listen": api, "services": []string{"StatsService"}}, "policy": map[string]any{"levels": map[string]any{"0": map[string]any{"statsUserUplink": true, "statsUserDownlink": true}}}}
		rules := xrayRouteRules(routes, outs, listenTags)
		balancers, observatory := xrayBalancers(outs)
		routing := map[string]any{"domainStrategy": "AsIs"}
		if len(rules) > 0 {
			routing["rules"] = rules
		}
		if len(balancers) > 0 {
			routing["balancers"] = balancers
		}
		cfg["routing"] = routing
		if observatory != nil {
			cfg["observatory"] = observatory
		}
	} else {
		cfg = map[string]any{"log": map[string]any{"level": "error"}, "inbounds": items, "outbounds": singBoxOutbounds(outs)}
		rules := append(singBoxSniffRules(inbounds, listenTags), singBoxRouteRules(routes, outs, listenTags)...)
		route := map[string]any{"rules": rules, "final": "direct"}
		if sets := singBoxRuleSets(routes); len(sets) > 0 {
			route["rule_set"] = sets
		}
		cfg["route"] = route
		applySingBoxDialStack(cfg, route, stack)
		// Optional observation is attached only by versions whose API is known.
		// The process adapter adds services for >=1.14, older versions still run.
	}
	if items == nil {
		cfg["inbounds"] = []any{}
	}
	raw, err := json.Marshal(cfg)
	return raw, warnings, len(items), err
}
