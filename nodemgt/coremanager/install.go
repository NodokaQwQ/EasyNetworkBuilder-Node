package coremanager

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	maxCoreArchiveBytes     = 256 << 20
	maxCoreBinaryBytes      = 256 << 20
	maxTarUncompressedBytes = 512 << 20
	maxTarEntries           = 10000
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
// user-supplied URL/path is executable. Archives are streamed to disk rather
// than buffered in RAM so low-memory hosts never OOM during core installs.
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
	if asset.URL == "" || asset.Size <= 0 || asset.Size > maxCoreArchiveBytes {
		return "", fmt.Errorf("official asset unavailable for this platform")
	}
	dir := filepath.Join(root, core, version)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	archivePath, written, sumHex, err := downloadAssetToTempFile(ctx, Client(), asset.URL, dir, maxCoreArchiveBytes)
	if err != nil {
		return "", err
	}
	defer os.Remove(archivePath)

	if written != asset.Size {
		return "", fmt.Errorf("release size mismatch")
	}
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
	if !strings.EqualFold(expected, sumHex) {
		return "", fmt.Errorf("missing or mismatched official SHA256")
	}

	tmpBinPath, err := extractBinaryToTempFile(ctx, core, version, archivePath, dir)
	if err != nil {
		return "", err
	}
	defer os.Remove(tmpBinPath)
	_ = os.Remove(archivePath)

	ef, err := elf.Open(tmpBinPath)
	if err != nil {
		return "", fmt.Errorf("invalid Linux core executable")
	}
	machine := elf.EM_X86_64
	if runtime.GOARCH == "arm64" {
		machine = elf.EM_AARCH64
	}
	validArch := ef.Machine == machine && ef.Class == elf.ELFCLASS64
	_ = ef.Close()
	if !validArch {
		return "", fmt.Errorf("core executable architecture mismatch")
	}

	dest := filepath.Join(dir, core)
	if err = os.Rename(tmpBinPath, dest); err != nil {
		return "", err
	}
	return dest, nil
}

func downloadAssetToTempFile(ctx context.Context, client *http.Client, address, dir string, limit int64) (string, int64, string, error) {
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil {
		return "", 0, "", err
	}
	req.Header.Set("User-Agent", "ENB-core-manager")
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", 0, "", fmt.Errorf("official release request: HTTP %d", resp.StatusCode)
	}
	f, err := os.CreateTemp(dir, ".archive-")
	if err != nil {
		return "", 0, "", err
	}
	tmpPath := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(resp.Body, limit+1))
	closeErr := f.Close()
	if copyErr != nil {
		return "", 0, "", copyErr
	}
	if closeErr != nil {
		return "", 0, "", closeErr
	}
	if written > limit {
		return "", 0, "", fmt.Errorf("release response too large")
	}
	cleanup = false
	return tmpPath, written, hex.EncodeToString(hasher.Sum(nil)), nil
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

func extractBinaryToTempFile(ctx context.Context, core, version, archivePath, dir string) (string, error) {
	dst, err := os.CreateTemp(dir, ".install-")
	if err != nil {
		return "", err
	}
	tmpPath := dst.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	var found bool
	if core == "xray" {
		z, e := zip.OpenReader(archivePath)
		if e != nil {
			_ = dst.Close()
			return "", e
		}
		defer z.Close()
		for _, f := range z.File {
			if err := ctx.Err(); err != nil {
				_ = dst.Close()
				return "", err
			}
			if f.Name == "xray" && f.Mode().IsRegular() {
				r, e := f.Open()
				if e != nil {
					_ = dst.Close()
					return "", e
				}
				err = copyCoreBinary(ctx, dst, r)
				_ = r.Close()
				found = true
				break
			}
		}
	} else {
		af, e := os.Open(archivePath)
		if e != nil {
			_ = dst.Close()
			return "", e
		}
		defer af.Close()
		g, e := gzip.NewReader(af)
		if e != nil {
			_ = dst.Close()
			return "", e
		}
		defer g.Close()
		bounded := &ctxBoundedReader{ctx: ctx, r: g, remaining: maxTarUncompressedBytes}
		t := tar.NewReader(bounded)
		entries := 0
		expected := fmt.Sprintf("sing-box-%s-linux-%s/sing-box", strings.TrimPrefix(version, "v"), runtime.GOARCH)
		for {
			if err := ctx.Err(); err != nil {
				_ = dst.Close()
				return "", err
			}
			entries++
			if entries > maxTarEntries {
				_ = dst.Close()
				return "", fmt.Errorf("archive has too many entries")
			}
			h, e := t.Next()
			if e == io.EOF {
				break
			}
			if e != nil {
				_ = dst.Close()
				return "", e
			}
			if path.Clean(h.Name) == expected && h.Name == expected && h.Typeflag == tar.TypeReg {
				err = copyCoreBinary(ctx, dst, t)
				found = true
				break
			}
		}
	}
	if err != nil {
		_ = dst.Close()
		return "", err
	}
	if !found {
		_ = dst.Close()
		return "", fmt.Errorf("archive has no Linux core executable")
	}
	if err = dst.Chmod(0700); err == nil {
		err = dst.Sync()
	}
	closeErr := dst.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	cleanup = false
	return tmpPath, nil
}

func copyCoreBinary(ctx context.Context, dst io.Writer, src io.Reader) error {
	var magic [4]byte
	if _, err := io.ReadFull(src, magic[:]); err != nil {
		return fmt.Errorf("archive has no Linux core executable")
	}
	if string(magic[:]) != "\x7fELF" {
		return fmt.Errorf("archive has no Linux core executable")
	}
	if _, err := dst.Write(magic[:]); err != nil {
		return err
	}
	bounded := &ctxBoundedReader{ctx: ctx, r: src, remaining: maxCoreBinaryBytes - 4 + 1}
	n, err := io.Copy(dst, bounded)
	if err != nil {
		return err
	}
	if n > maxCoreBinaryBytes-4 {
		return fmt.Errorf("core executable too large")
	}
	return nil
}
