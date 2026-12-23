//go:build !linux && !windows

package firewall

import v2 "github.com/NodokaQwQ/EasyNetworkBuilder-Node/protocol/v2"

func keepRules(intent v2.FirewallIntent) []v2.FirewallRule {
	return filterOmittedKeep(intent, keepTCP(sshPortOf(intent), "SSH"))
}
