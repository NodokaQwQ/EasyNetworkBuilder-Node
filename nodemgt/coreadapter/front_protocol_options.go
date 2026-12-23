package coreadapter

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

func inboundWSRawPath(in InboundSpec) string {
	stream := optionMap(in.StreamJSON)
	ws, _ := stream["wsSettings"].(map[string]any)
	path, _ := ws["path"].(string)
	return path
}

func applyFrontTLSOptions(cfg *tls.Config, in InboundSpec) {
	s := optionMap(in.SettingsJSON)
	versions := map[string]uint16{"1.0": tls.VersionTLS10, "1.1": tls.VersionTLS11, "1.2": tls.VersionTLS12, "1.3": tls.VersionTLS13}
	if v, ok := versions[firstString(s["tls_min_version"])]; ok {
		cfg.MinVersion = v
	}
	if v, ok := versions[firstString(s["tls_max_version"])]; ok {
		cfg.MaxVersion = v
	}
	if v, ok := s["tls_session_resumption"].(bool); ok {
		cfg.SessionTicketsDisabled = !v
	}
	if reject, _ := s["tls_reject_unknown_sni"].(bool); reject {
		cfg.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if hello.ServerName == "" {
				return nil, fmt.Errorf("unknown SNI")
			}
			for _, cert := range cfg.Certificates {
				leaf := cert.Leaf
				if leaf == nil && len(cert.Certificate) > 0 {
					leaf, _ = x509.ParseCertificate(cert.Certificate[0])
				}
				if leaf != nil && leaf.VerifyHostname(hello.ServerName) == nil {
					return nil, nil
				}
			}
			return nil, fmt.Errorf("unknown SNI")
		}
	}
}

type prefixedWSConn struct {
	net.Conn
	reader io.Reader
}

func (c *prefixedWSConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

type heartbeatWSConn struct {
	net.Conn
	stop func()
}

func (c *heartbeatWSConn) Close() error { c.stop(); return c.Conn.Close() }

func startFrontWSHeartbeat(conn *websocket.Conn, period time.Duration) func() {
	done := make(chan struct{})
	var once sync.Once
	go func() {
		ticker := time.NewTicker(period)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
					return
				}
			}
		}
	}()
	return func() { once.Do(func() { close(done) }) }
}
