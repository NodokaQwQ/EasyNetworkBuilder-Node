package monitoring

import (
	"net"
	"testing"
	"time"
)

func resetIPTestState(t *testing.T, v4, v6 string) {
	t.Helper()
	orig4, orig6 := flags.CustomIpv4, flags.CustomIpv6
	origNic := flags.GetIpAddrFromNic
	origProbe4, origProbe6 := probeIPv4, probeIPv6
	t.Cleanup(func() {
		flags.CustomIpv4 = orig4
		flags.CustomIpv6 = orig6
		flags.GetIpAddrFromNic = origNic
		probeIPv4 = origProbe4
		probeIPv6 = origProbe6
		publicIPCache.reset()
		nicIPCache.reset()
	})

	flags.GetIpAddrFromNic = false
	flags.CustomIpv4 = ""
	flags.CustomIpv6 = ""
	probeIPv4 = func() (string, error) { return v4, nil }
	probeIPv6 = func() (string, error) { return v6, nil }
	publicIPCache.reset()
	nicIPCache.reset()
}

func TestGetIPAddressProbesInsteadOfOldCustomOverride(t *testing.T) {
	resetIPTestState(t, "203.0.113.9", "2001:db8::9")
	// Old managed deployments may still inject stale AGENT_CUSTOM_IPV6 values.
	flags.CustomIpv4 = "192.0.2.1"
	flags.CustomIpv6 = "2001:db8::1"

	v4, v6, err := GetIPAddress()
	if err != nil {
		t.Fatal(err)
	}
	if v4 != "203.0.113.9" || v6 != "2001:db8::9" {
		t.Fatalf("GetIPAddress() = %s %s", v4, v6)
	}
}

func TestGetIPAddressCustomIsFallbackWhenProbeFails(t *testing.T) {
	resetIPTestState(t, "", "")
	flags.CustomIpv4 = "203.0.113.9"
	flags.CustomIpv6 = "2001:db8::9"

	v4, v6, err := GetIPAddress()
	if err != nil {
		t.Fatal(err)
	}
	if v4 != "203.0.113.9" || v6 != "2001:db8::9" {
		t.Fatalf("GetIPAddress() = %s %s", v4, v6)
	}
}

func TestGetIPAddressCachesFor24Hours(t *testing.T) {
	resetIPTestState(t, "203.0.113.9", "2001:db8::9")
	if completePublicIPTTL != 24*time.Hour {
		t.Fatalf("completePublicIPTTL = %s, want 24h", completePublicIPTTL)
	}
	probes := 0
	probeIPv4 = func() (string, error) { probes++; return "203.0.113.9", nil }
	probeIPv6 = func() (string, error) { probes++; return "2001:db8::9", nil }

	if _, _, err := GetIPAddress(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := GetIPAddress(); err != nil {
		t.Fatal(err)
	}
	if probes != 2 {
		t.Fatalf("probes = %d, want 2 (one per family)", probes)
	}
}

func TestGetIPAddressRefreshesAfter24Hours(t *testing.T) {
	resetIPTestState(t, "203.0.113.9", "2001:db8::9")
	if _, _, err := GetIPAddress(); err != nil {
		t.Fatal(err)
	}
	publicIPCache.mu.Lock()
	publicIPCache.at = time.Now().Add(-24*time.Hour - time.Second)
	publicIPCache.mu.Unlock()
	probeIPv4 = func() (string, error) { return "203.0.113.10", nil }
	probeIPv6 = func() (string, error) { return "2001:db8::a", nil }

	v4, v6, err := GetIPAddress()
	if err != nil {
		t.Fatal(err)
	}
	if v4 != "203.0.113.10" || v6 != "2001:db8::a" {
		t.Fatalf("GetIPAddress() after TTL = %s %s", v4, v6)
	}
}

func TestGetIPAddressFallsBackToCachedValueWhenProbeFails(t *testing.T) {
	resetIPTestState(t, "203.0.113.9", "2001:db8::9")
	if _, _, err := GetIPAddress(); err != nil {
		t.Fatal(err)
	}
	publicIPCache.mu.Lock()
	publicIPCache.at = time.Now().Add(-24*time.Hour - time.Second)
	publicIPCache.mu.Unlock()
	probeIPv4 = func() (string, error) { return "", nil }
	probeIPv6 = func() (string, error) { return "", nil }

	v4, v6, err := GetIPAddress()
	if err != nil {
		t.Fatal(err)
	}
	if v4 != "203.0.113.9" || v6 != "2001:db8::9" {
		t.Fatalf("fallback GetIPAddress() = %s %s", v4, v6)
	}
}

func TestPublicIPCacheSkipsMissingHostStack(t *testing.T) {
	if publicIPCacheDurationForStacks(publicIPPair{v4: "203.0.113.9"}, true, false) != completePublicIPTTL {
		t.Fatal("v4-only host must not keep probing v6")
	}
	if publicIPCacheDurationForStacks(publicIPPair{v4: "203.0.113.9"}, true, true) != incompletePublicIPTTL {
		t.Fatal("dual-stack host missing v6 must retry")
	}
}

func TestPublicIPCacheRetriesMissingFamilySoon(t *testing.T) {
	if publicIPCacheDuration(publicIPPair{v4: "203.0.113.9"}) != incompletePublicIPTTL {
		t.Fatal("v4-only must retry soon so a later v6 is not stuck for hours")
	}
	if publicIPCacheDuration(publicIPPair{v6: "2001:db8::9"}) != incompletePublicIPTTL {
		t.Fatal("v6-only must retry soon so a later v4 is not stuck for hours")
	}
	if publicIPCacheDuration(publicIPPair{v4: "203.0.113.9", v6: "2001:db8::9"}) != completePublicIPTTL {
		t.Fatal("a complete pair may cache longer")
	}
	if incompletePublicIPTTL >= time.Minute {
		t.Fatal("missing-family retry must be well under the old 6h public IP cache")
	}
}

func TestMergePublicIPKeepsLastGoodOnLookupMiss(t *testing.T) {
	got := mergePublicIP(publicIPPair{v4: "203.0.113.9", v6: "2001:db8::9"}, publicIPPair{v4: "203.0.113.10"})
	if got.v4 != "203.0.113.10" || got.v6 != "2001:db8::9" {
		t.Fatalf("mergePublicIP() = %+v", got)
	}
	got = mergePublicIP(publicIPPair{v4: "203.0.113.9"}, publicIPPair{v6: "2001:db8::2"})
	if got.v4 != "203.0.113.9" || got.v6 != "2001:db8::2" {
		t.Fatalf("mergePublicIP() missing family = %+v", got)
	}
}

func TestStacksFromLocalAddrsSkipLoopbackAndLinkLocal(t *testing.T) {
	v4, v6 := stacksFromLocalAddrs([]net.Addr{
		&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
		&net.IPNet{IP: net.ParseIP("::1"), Mask: net.CIDRMask(128, 128)},
		&net.IPNet{IP: net.ParseIP("fe80::1"), Mask: net.CIDRMask(64, 128)},
	})
	if v4 || v6 {
		t.Fatal("loopback and link-local must not count as a reported stack")
	}
	v4, v6 = stacksFromLocalAddrs([]net.Addr{
		&net.IPNet{IP: net.ParseIP("203.0.113.9"), Mask: net.CIDRMask(24, 32)},
		&net.IPNet{IP: net.ParseIP("2001:db8::9"), Mask: net.CIDRMask(64, 128)},
	})
	if !v4 || !v6 {
		t.Fatalf("global unicast must count, got v4=%v v6=%v", v4, v6)
	}
}

func TestCachedHostIdentityStable(t *testing.T) {
	osNameCache.reset()
	kernelCache.reset()
	if first, second := CachedOSName(), CachedOSName(); first == "" || first != second {
		t.Fatalf("CachedOSName %q vs %q", first, second)
	}
	if first, second := CachedKernelVersion(), CachedKernelVersion(); first != second {
		t.Fatalf("CachedKernelVersion %q vs %q", first, second)
	}
}
