package certstore

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const maxPEMFileBytes = 1 << 20

func readRegularPEMFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("certificate path must be a regular file")
	}
	if info.Size() > maxPEMFileBytes {
		return nil, fmt.Errorf("certificate file exceeds %d bytes", maxPEMFileBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPEMFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxPEMFileBytes {
		return nil, fmt.Errorf("certificate file exceeds %d bytes", maxPEMFileBytes)
	}
	return data, nil
}

type Store struct {
	dir   string
	mu    sync.Mutex
	files map[string]binding
}

type binding struct {
	ID       string
	Domain   string
	CertPath string
	KeyPath  string
	LastFP   string
	LastErr  string
}

type FileInfo struct {
	ID          string
	Domain      string
	Fingerprint string
	Issuer      string
	NotAfter    time.Time
	Err         error
	Changed     bool
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{dir: dir, files: map[string]binding{}}, nil
}

func fileKey(domain string) string {
	key, err := validateDomainKey(domain)
	if err != nil {
		return ""
	}
	return key
}

func validateDomainKey(domain string) (string, error) {
	raw := strings.TrimSpace(domain)
	if raw == "" {
		return "", fmt.Errorf("invalid domain: empty")
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c <= 0x20 || c >= 0x7f || c == '/' || c == '\\' || c == ':' {
			return "", fmt.Errorf("invalid domain %q", domain)
		}
	}
	if strings.Contains(raw, "..") {
		return "", fmt.Errorf("invalid domain %q", domain)
	}
	d := strings.ToLower(raw)
	d = strings.TrimSuffix(d, ".")
	d = strings.TrimPrefix(d, "*.")
	if d == "" || len(d) > 253 || strings.Contains(d, "*") {
		return "", fmt.Errorf("invalid domain %q", domain)
	}
	labels := strings.Split(d, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return "", fmt.Errorf("invalid domain %q", domain)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", fmt.Errorf("invalid domain %q", domain)
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return "", fmt.Errorf("invalid domain %q", domain)
			}
		}
	}
	return d, nil
}

func (s *Store) safeStorePath(filename string) (string, error) {
	base := filepath.Clean(s.dir)
	target := filepath.Join(base, filename)
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) ||
		filepath.Dir(rel) != "." {
		return "", fmt.Errorf("unsafe certificate path %q", filename)
	}
	return target, nil
}

func uniqueDNS(names []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(names))
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		n = strings.TrimSuffix(n, ".")
		if n == "" {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}

func commonName(names []string) string {
	for _, n := range names {
		if !strings.HasPrefix(n, "*.") {
			return n
		}
	}
	if len(names) == 0 {
		return ""
	}
	return strings.TrimPrefix(names[0], "*.")
}

func (s *Store) GenerateCSR(domain string, names ...string) (keyPEM, csrPEM string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keyName, err := validateDomainKey(domain)
	if err != nil {
		return "", "", err
	}
	keyNextPath, err := s.safeStorePath(keyName + ".key.next")
	if err != nil {
		return "", "", err
	}
	dnsNames := uniqueDNS(names)
	if len(dnsNames) == 0 {
		dnsNames = uniqueDNS([]string{domain})
	}
	if len(dnsNames) == 0 {
		return "", "", fmt.Errorf("domain required")
	}
	for _, n := range dnsNames {
		if _, err := validateDomainKey(n); err != nil {
			return "", "", err
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", "", err
	}
	keyPEMBytes := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tpl := &x509.CertificateRequest{Subject: pkix.Name{CommonName: commonName(dnsNames)}, DNSNames: dnsNames}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, tpl, key)
	if err != nil {
		return "", "", err
	}
	csrPEMBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
	if err := os.WriteFile(keyNextPath, keyPEMBytes, 0o600); err != nil {
		return "", "", err
	}
	return string(keyPEMBytes), string(csrPEMBytes), nil
}

func (s *Store) SaveChain(domain, chainPEM string) error {
	return s.SaveChainKey(domain, chainPEM, "")
}

func (s *Store) SaveChainKey(domain, chainPEM, keyPEM string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	keyName, err := validateDomainKey(domain)
	if err != nil {
		return err
	}
	crtNext, err := s.safeStorePath(keyName + ".crt.next")
	if err != nil {
		return err
	}
	keyNext, err := s.safeStorePath(keyName + ".key.next")
	if err != nil {
		return err
	}
	crtLive, err := s.safeStorePath(keyName + ".crt")
	if err != nil {
		return err
	}
	keyLive, err := s.safeStorePath(keyName + ".key")
	if err != nil {
		return err
	}
	// Validate the key pair in memory BEFORE touching any staged or live files
	// so a rejected update never leaves a bad .key.next file behind.
	var keyBytes []byte
	usingSuppliedKey := strings.TrimSpace(keyPEM) != ""
	usingStagedKey := false
	if usingSuppliedKey {
		keyBytes = []byte(keyPEM)
	} else if _, err := os.Stat(keyNext); err == nil {
		usingStagedKey = true
		keyBytes, err = readRegularPEMFile(keyNext)
		if err != nil {
			return err
		}
	} else {
		keyBytes, err = readRegularPEMFile(keyLive)
		if err != nil {
			return err
		}
	}
	if _, err := tls.X509KeyPair([]byte(chainPEM), keyBytes); err != nil {
		return err
	}
	if usingSuppliedKey {
		if err := os.WriteFile(keyNext, keyBytes, 0o600); err != nil {
			return err
		}
	}
	if err := os.WriteFile(crtNext, []byte(chainPEM), 0o600); err != nil {
		if usingSuppliedKey {
			_ = os.Remove(keyNext)
		}
		return err
	}
	if err := os.Rename(crtNext, crtLive); err != nil {
		_ = os.Remove(crtNext)
		if usingSuppliedKey {
			_ = os.Remove(keyNext)
		}
		return err
	}
	if usingSuppliedKey || usingStagedKey {
		if err := os.Rename(keyNext, keyLive); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) BindFile(id, domain, certPath, keyPath string) {
	domain = strings.TrimSpace(domain)
	certPath = strings.TrimSpace(certPath)
	keyPath = strings.TrimSpace(keyPath)
	if domain == "" || certPath == "" || keyPath == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.files == nil {
		s.files = map[string]binding{}
	}
	id = strings.TrimSpace(id)
	prev := s.files[domain]
	lastFP := prev.LastFP
	lastErr := prev.LastErr
	if prev.CertPath != certPath || prev.KeyPath != keyPath || prev.ID != id {
		lastFP = ""
		lastErr = ""
	}
	s.files[domain] = binding{
		ID:       id,
		Domain:   domain,
		CertPath: certPath,
		KeyPath:  keyPath,
		LastFP:   lastFP,
		LastErr:  lastErr,
	}
}

func (s *Store) UnbindMissing(keep map[string]struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for domain := range s.files {
		if _, ok := keep[domain]; !ok {
			delete(s.files, domain)
		}
	}
}

func (s *Store) RememberFingerprint(domain, fp string) {
	domain = strings.TrimSpace(domain)
	if domain == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.files[domain]
	if !ok {
		return
	}
	b.LastFP = fp
	b.LastErr = ""
	s.files[domain] = b
}

func (s *Store) RememberError(domain, errMsg string) {
	domain = strings.TrimSpace(domain)
	if domain == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.files[domain]
	if !ok {
		return
	}
	b.LastErr = errMsg
	s.files[domain] = b
}

func (s *Store) InspectFiles() []FileInfo {
	s.mu.Lock()
	list := make([]binding, 0, len(s.files))
	for _, b := range s.files {
		list = append(list, b)
	}
	s.mu.Unlock()
	out := make([]FileInfo, 0, len(list))
	for _, b := range list {
		info := FileInfo{ID: b.ID, Domain: b.Domain}
		certPEM, err := readRegularPEMFile(b.CertPath)
		if err != nil {
			info.Err = err
			info.Changed = b.LastErr != err.Error()
			out = append(out, info)
			continue
		}
		keyPEM, err := readRegularPEMFile(b.KeyPath)
		if err != nil {
			info.Err = err
			info.Changed = b.LastErr != err.Error()
			out = append(out, info)
			continue
		}
		fp, issuer, notAfter, err := parseLeaf(certPEM, keyPEM)
		if err != nil {
			info.Err = err
			info.Changed = b.LastErr != err.Error()
			out = append(out, info)
			continue
		}
		info.Fingerprint = fp
		info.Issuer = issuer
		info.NotAfter = notAfter
		info.Changed = b.LastFP != fp
		out = append(out, info)
	}
	return out
}

func (s *Store) PEM(domain string) (certPEM, keyPEM []byte, err error) {
	s.mu.Lock()
	b, ok := s.files[domain]
	s.mu.Unlock()
	if ok {
		certPEM, err = readRegularPEMFile(b.CertPath)
		if err != nil {
			return nil, nil, err
		}
		keyPEM, err = readRegularPEMFile(b.KeyPath)
		return certPEM, keyPEM, err
	}
	keyName, err := validateDomainKey(domain)
	if err != nil {
		return nil, nil, err
	}
	crtPath, err := s.safeStorePath(keyName + ".crt")
	if err != nil {
		return nil, nil, err
	}
	keyPath, err := s.safeStorePath(keyName + ".key")
	if err != nil {
		return nil, nil, err
	}
	certPEM, err = readRegularPEMFile(crtPath)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err = readRegularPEMFile(keyPath)
	return certPEM, keyPEM, err
}

func (s *Store) TLSConfig(domain string) (*tls.Config, string, error) {
	certPEM, keyPEM, err := s.PEM(domain)
	if err != nil {
		return nil, "", err
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, "", err
	}
	if len(pair.Certificate) == 0 {
		return nil, "", fmt.Errorf("empty certificate")
	}
	fp := sha256.Sum256(pair.Certificate[0])
	return &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}, hex.EncodeToString(fp[:]), nil
}

func parseLeaf(certPEM, keyPEM []byte) (fp, issuer string, notAfter time.Time, err error) {
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return "", "", time.Time{}, err
	}
	if len(pair.Certificate) == 0 {
		return "", "", time.Time{}, fmt.Errorf("empty certificate")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return "", "", time.Time{}, err
	}
	sum := sha256.Sum256(pair.Certificate[0])
	issuer = strings.TrimSpace(leaf.Issuer.CommonName)
	if len(leaf.Issuer.Organization) > 0 {
		if org := strings.TrimSpace(leaf.Issuer.Organization[0]); org != "" {
			issuer = org
		}
	}
	return hex.EncodeToString(sum[:]), issuer, leaf.NotAfter, nil
}
