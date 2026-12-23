package coremanager

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

func assetName(core, version, goos, arch string) (string, error) {
	if goos != "linux" {
		return "", fmt.Errorf("independent cores currently support Linux only")
	}
	if arch != "amd64" && arch != "arm64" {
		return "", fmt.Errorf("unsupported core architecture: %s", arch)
	}
	if core == "sing-box" {
		return fmt.Sprintf("sing-box-%s-linux-%s.tar.gz", strings.TrimPrefix(version, "v"), arch), nil
	}
	if core == "xray" {
		if arch == "amd64" {
			return "Xray-linux-64.zip", nil
		}
		return "Xray-linux-arm64-v8a.zip", nil
	}
	return "", fmt.Errorf("unknown core")
}

// Install accepts only metadata re-resolved from the official repository. No
// user-supplied URL/path is executable. Archives are never extracted wholesale.
func Install(ctx context.Context, root, core, version string) (string, error) {
	name, err := assetName(core, version, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return "", err
	}
	release, err := Resolve(ctx, core, version)
	if err != nil {
		return "", err
	}
	var asset Asset
	for _, a := range release.Assets {
		if a.Name == name && officialAsset(core, version, a) {
			asset = a
			break
		}
	}
	if asset.URL == "" || asset.Size <= 0 || asset.Size > 256<<20 {
		return "", fmt.Errorf("official asset unavailable for this platform")
	}
	raw, err := request(ctx, Client(), asset.URL, 256<<20)
	if err != nil {
		return "", err
	}
	if int64(len(raw)) != asset.Size {
		return "", fmt.Errorf("release size mismatch")
	}
	sum := sha256.Sum256(raw)
	expected := strings.TrimPrefix(asset.Digest, "sha256:")
	if !strings.HasPrefix(asset.Digest, "sha256:") || len(expected) != 64 {
		// Older releases predate GitHub asset digests. Use their official
		// checksums, never silently accept an unverified downgrade archive.
		expected = ""
		for _, a := range release.Assets {
			if !officialAsset(core, version, a) {
				continue
			}
			if a.Name != name+".dgst" && !strings.Contains(strings.ToLower(a.Name), "checksum") {
				continue
			}
			checks, e := request(ctx, Client(), a.URL, 2<<20)
			if e != nil {
				return "", e
			}
			for _, line := range strings.Split(string(checks), "\n") {
				if sum := checksumLine(line, name, a.Name == name+".dgst"); sum != "" {
					if expected != "" && expected != sum {
						return "", fmt.Errorf("conflicting official SHA256")
					}
					expected = sum
				}
			}
		}
	}
	if !strings.EqualFold(expected, hex.EncodeToString(sum[:])) {
		return "", fmt.Errorf("missing or mismatched official SHA256")
	}
	binary, err := extractBinary(ctx, core, version, raw)
	if err != nil {
		return "", err
	}
	ef, err := elf.NewFile(bytes.NewReader(binary))
	if err != nil {
		return "", fmt.Errorf("invalid Linux core executable")
	}
	defer ef.Close()
	machine := elf.EM_X86_64
	if runtime.GOARCH == "arm64" {
		machine = elf.EM_AARCH64
	}
	if ef.Machine != machine || ef.Class != elf.ELFCLASS64 {
		return "", fmt.Errorf("core executable architecture mismatch")
	}
	dir := filepath.Join(root, core, version)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".install-")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(binary); err == nil {
		err = f.Chmod(0700)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	dest := filepath.Join(dir, core)
	if err = os.Rename(tmp, dest); err != nil {
		return "", err
	}
	return dest, nil
}

func checksumLine(line, name string, dgst bool) string {
	fields := strings.Fields(line)
	valid := func(s string) string {
		b, err := hex.DecodeString(s)
		if err == nil && len(b) == 32 {
			return strings.ToLower(s)
		}
		return ""
	}
	if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
		return valid(fields[0])
	}
	// Xray's per-archive .dgst also uses "SHA256= <hex>".
	if dgst && len(fields) == 2 && strings.TrimSuffix(strings.ToUpper(fields[0]), "=") == "SHA256" {
		return valid(fields[1])
	}
	if len(fields) == 4 && strings.EqualFold(fields[0], "SHA256") && fields[1] == "("+name+")" && fields[2] == "=" {
		return valid(fields[3])
	}
	return ""
}

const (
	maxTarUncompressedBytes = 512 << 20
	maxTarEntries           = 10000
)

type ctxBoundedReader struct {
	ctx       context.Context
	r         io.Reader
	remaining int64
}

func (c *ctxBoundedReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	if c.remaining <= 0 {
		return 0, fmt.Errorf("archive uncompressed stream exceeds size budget")
	}
	if int64(len(p)) > c.remaining {
		p = p[:c.remaining]
	}
	n, err := c.r.Read(p)
	c.remaining -= int64(n)
	return n, err
}

func extractBinary(ctx context.Context, core, version string, raw []byte) ([]byte, error) {
	var binary []byte
	var err error
	if core == "xray" {
		z, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if e != nil {
			return nil, e
		}
		for _, f := range z.File {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if f.Name == "xray" && f.Mode().IsRegular() {
				r, e := f.Open()
				if e != nil {
					return nil, e
				}
				binary, err = readBinary(r)
				r.Close()
				break
			}
		}
	} else {
		g, e := gzip.NewReader(bytes.NewReader(raw))
		if e != nil {
			return nil, e
		}
		defer g.Close()
		bounded := &ctxBoundedReader{ctx: ctx, r: g, remaining: maxTarUncompressedBytes}
		t := tar.NewReader(bounded)
		entries := 0
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			entries++
			if entries > maxTarEntries {
				return nil, fmt.Errorf("archive has too many entries")
			}
			h, e := t.Next()
			if e == io.EOF {
				break
			}
			if e != nil {
				return nil, e
			}
			expected := fmt.Sprintf("sing-box-%s-linux-%s/sing-box", strings.TrimPrefix(version, "v"), runtime.GOARCH)
			if path.Clean(h.Name) == expected && h.Name == expected && h.Typeflag == tar.TypeReg {
				binary, err = readBinary(t)
				break
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if len(binary) < 4 || string(binary[:4]) != "\x7fELF" {
		return nil, fmt.Errorf("archive has no Linux core executable")
	}
	return binary, nil
}

func readBinary(r io.Reader) ([]byte, error) {
	b, e := io.ReadAll(io.LimitReader(r, 256<<20+1))
	if len(b) > 256<<20 {
		return nil, fmt.Errorf("core executable too large")
	}
	return b, e
}
