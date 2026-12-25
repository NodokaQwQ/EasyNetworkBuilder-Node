package monitoring

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"time"

	"github.com/NodokaQwQ/EasyNetworkBuilder-Node/dnsresolver"
)

var (
	// 创建适用于IPv4和IPv6的HTTP客户端
	ipv4HTTPClient = &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				dialer := dnsresolver.GetNetDialer(15 * time.Second)
				return dialer.DialContext(ctx, "tcp4", addr) // 锁v4防止出现问题
			},
			DisableKeepAlives:     true,
			MaxIdleConns:          1,
			IdleConnTimeout:       5 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		},
		Timeout: 15 * time.Second,
	}
	ipv6HTTPClient = &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				dialer := dnsresolver.GetNetDialer(15 * time.Second)
				return dialer.DialContext(ctx, "tcp6", addr) // 锁v6防止出现问题
			},
			DisableKeepAlives:     true,
			MaxIdleConns:          1,
			IdleConnTimeout:       5 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		},
		Timeout: 15 * time.Second,
	}
	userAgent   = "curl/8.0.1"
	ipv4Pattern = regexp.MustCompile(`\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}`)
	ipv6Pattern = regexp.MustCompile(`(([0-9A-Fa-f]{1,4}:){7})([0-9A-Fa-f]{1,4})|(([0-9A-Fa-f]{1,4}:){1,6}:)(([0-9A-Fa-f]{1,4}:){0,4})([0-9A-Fa-f]{0,4})`)
)

func GetIPv4Address() (string, error) {

	webAPIs := []string{
		"https://www.visa.cn/cdn-cgi/trace",
		"https://www.qualcomm.cn/cdn-cgi/trace",
		"https://www.toutiao.com/stream/widget/local_weather/data/",
		"https://edge-ip.html.zone/geo",
		"https://vercel-ip.html.zone/geo",
		"http://ipv4.ip.sb",
		"https://api.ipify.org?format=json",
	}

	for _, api := range webAPIs {
		// get ipv4
		req, err := http.NewRequest("GET", api, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", userAgent)
		resp, err := ipv4HTTPClient.Do(req)
		if err != nil {
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close() // 获取后立即关闭防止堵塞
		if err != nil {
			continue
		}
		ipv4 := ipv4Pattern.FindString(string(body))
		if ipv4 != "" {
			log.Printf("Get IPV4 Success: %s", ipv4)
			return ipv4, nil
		}
	}
	return "", nil
}

func GetIPv6Address() (string, error) {

	webAPIs := []string{
		"https://v6.ip.zxinc.org/info.php?type=json",
		"https://api6.ipify.org?format=json",
		"https://ipv6.icanhazip.com",
		"http://api-ipv6.ip.sb/geoip",
	}

	for _, api := range webAPIs {
		// get ipv6
		req, err := http.NewRequest("GET", api, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", userAgent)
		resp, err := ipv6HTTPClient.Do(req)
		if err != nil {
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close() // 获取后立即关闭防止堵塞
		if err != nil {
			continue
		}

		ipv6 := ipv6Pattern.FindString(string(body))
		if ipv6 != "" {
			log.Printf("Get IPV6 Success:  %s", ipv6)
			return ipv6, nil
		}
	}
	return "", nil
}

type publicIPPair struct {
	v4 string
	v6 string
}

var (
	publicIPCache ttlCache[publicIPPair]
	nicIPCache    ttlCache[publicIPPair]
	probeIPv4     = GetIPv4Address
	probeIPv6     = GetIPv6Address
)

func GetIPAddress() (ipv4, ipv6 string, err error) {
	if flags.GetIpAddrFromNic {
		pair := nicIPCache.get(nicIPCacheTTL, lookupNICIP)
		if pair.v4 != "" || pair.v6 != "" {
			ipv4, ipv6 = clipToLocalStacks(pair.v4, pair.v6)
			return ipv4, ipv6, nil
		}
	}

	// The Node probes its own public addresses. Custom addresses are only a
	// fallback when detection has never succeeded, not a permanent override:
	// deployments that still carry an old AGENT_CUSTOM_IPV6 value must pick up
	// provider-side address rotations without a redeploy.
	cached := lookupPublicIPCached()
	ipv4, ipv6 = cached.v4, cached.v6
	if ipv4 == "" {
		ipv4 = flags.CustomIpv4
	}
	if ipv6 == "" {
		ipv6 = flags.CustomIpv6
	}
	ipv4, ipv6 = clipToLocalStacks(ipv4, ipv6)
	return ipv4, ipv6, nil
}

func publicIPCacheDuration(pair publicIPPair) time.Duration {
	if pair.v4 == "" || pair.v6 == "" {
		return incompletePublicIPTTL
	}
	return completePublicIPTTL
}

func mergePublicIP(prev, next publicIPPair) publicIPPair {
	if next.v4 != "" {
		prev.v4 = next.v4
	}
	if next.v6 != "" {
		prev.v6 = next.v6
	}
	return prev
}

func clipToLocalStacks(ipv4, ipv6 string) (string, string) {
	have4, have6, ok := inspectLocalStacks()
	if !ok {
		return ipv4, ipv6
	}
	if !have4 && flags.CustomIpv4 == "" {
		ipv4 = ""
	}
	if !have6 && flags.CustomIpv6 == "" {
		ipv6 = ""
	}
	return ipv4, ipv6
}

func inspectLocalStacks() (v4, v6, ok bool) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false, false, false
	}
	v4, v6 = stacksFromLocalAddrs(addrs)
	return v4, v6, true
}

func stacksFromLocalAddrs(addrs []net.Addr) (v4, v6 bool) {
	for _, addr := range addrs {
		var ip net.IP
		switch typed := addr.(type) {
		case *net.IPNet:
			ip = typed.IP
		case *net.IPAddr:
			ip = typed.IP
		}
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			continue
		}
		if ip.To4() != nil {
			v4 = true
			continue
		}
		v6 = true
	}
	return v4, v6
}

func lookupNICIP() publicIPPair {
	allowNics, err := InterfaceList()
	if err != nil {
		log.Printf("Get Interface List Error: %v", err)
		return publicIPPair{}
	}
	v4, v6 := getIPFromInterfaces(allowNics)
	if v4 != "" || v6 != "" {
		log.Printf("Get IP from NIC - IPv4: %s, IPv6: %s", v4, v6)
	}
	return publicIPPair{v4: v4, v6: v6}
}

func lookupPublicIPCached() publicIPPair {
	publicIPCache.mu.Lock()
	cached := publicIPCache.ok
	prev := publicIPCache.val
	at := publicIPCache.at
	publicIPCache.mu.Unlock()
	if cached && (prev.v4 != "" || prev.v6 != "") && time.Since(at) < livePublicIPCacheDuration(prev) {
		return prev
	}

	pair := lookupPublicIP()
	merged := mergePublicIP(prev, pair)
	if pair.v4 == "" && pair.v6 == "" {
		// All probes failed: retain the last successfully cached addresses.
		// Retry on the short incomplete interval instead of treating the
		// fallback as a fresh 24-hour success.
		if prev.v4 != "" || prev.v6 != "" {
			storePublicIPCache(prev, incompletePublicIPTTL)
		}
		return merged
	}
	if probeMissedExpectedFamily(pair) {
		// One family failed while the other may have changed. Serve the merged
		// fallback value but retry that family soon rather than pinning it for 24h.
		storePublicIPCache(merged, incompletePublicIPTTL)
		return merged
	}
	storePublicIPCache(merged, 0)
	return merged
}

func storePublicIPCache(pair publicIPPair, retryAfter time.Duration) {
	now := time.Now()
	at := now
	if retryAfter > 0 {
		duration := livePublicIPCacheDuration(pair)
		if duration > retryAfter {
			at = now.Add(retryAfter - duration)
		}
	}
	publicIPCache.mu.Lock()
	publicIPCache.val = pair
	publicIPCache.at = at
	publicIPCache.ok = true
	publicIPCache.mu.Unlock()
}

func probeMissedExpectedFamily(pair publicIPPair) bool {
	have4, have6, ok := inspectLocalStacks()
	if !ok {
		have4, have6 = true, true
	}
	return (have4 && pair.v4 == "") || (have6 && pair.v6 == "")
}

func lookupPublicIP() publicIPPair {
	have4, have6, ok := inspectLocalStacks()
	if !ok {
		have4, have6 = true, true
	}
	var pair publicIPPair
	var err error
	if have4 {
		pair.v4, err = probeIPv4()
		if err != nil {
			log.Printf("Get IPV4 Error: %v", err)
			pair.v4 = ""
		}
	}
	if have6 {
		pair.v6, err = probeIPv6()
		if err != nil {
			log.Printf("Get IPV6 Error: %v", err)
			pair.v6 = ""
		}
	}
	return pair
}

func livePublicIPCacheDuration(pair publicIPPair) time.Duration {
	have4, have6, ok := inspectLocalStacks()
	if !ok {
		return publicIPCacheDuration(pair)
	}
	return publicIPCacheDurationForStacks(pair, have4, have6)
}

func publicIPCacheDurationForStacks(pair publicIPPair, have4, have6 bool) time.Duration {
	if (have4 && pair.v4 == "") || (have6 && pair.v6 == "") {
		return incompletePublicIPTTL
	}
	return completePublicIPTTL
}

// getIPFromInterfaces 从指定的网卡接口获取 IPv4 和 IPv6 地址
func getIPFromInterfaces(nicNames []string) (ipv4, ipv6 string) {
	interfaces, err := net.Interfaces()
	if err != nil {
		log.Printf("Failed to get network interfaces: %v", err)
		return "", ""
	}
	for _, iface := range interfaces {
		// 检查接口是否在允许列表中
		if !func(slice []string, item string) bool {
			for _, s := range slice {
				if s == item {
					return true
				}
			}
			return false
		}(nicNames, iface.Name) {
			continue
		}

		// 跳过未启动的接口
		if iface.Flags&net.FlagUp == 0 {
			continue
		}

		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}

		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}

			if ip == nil || ip.IsLoopback() {
				continue
			}

			// 获取 IPv4 地址
			if ipv4 == "" && ip.To4() != nil {
				ipv4 = ip.String()
			}

			// 获取 IPv6 地址（排除链路本地地址）
			if ipv6 == "" && ip.To4() == nil && !ip.IsLinkLocalUnicast() {
				ipv6 = ip.String()
			}

			// 如果已经找到 IPv4 和 IPv6,提前返回
			if ipv4 != "" && ipv6 != "" {
				return ipv4, ipv6
			}
		}
	}

	return ipv4, ipv6
}
