package coremanager

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestStreamingExtractBinaryZipAndTarGz(t *testing.T) {
	dir := t.TempDir()
	fakeELF := append([]byte("\x7fELF"), bytes.Repeat([]byte{0x42}, 128)...)

	// 1. xray zip streaming extraction
	zipPath := filepath.Join(dir, "xray.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	w, err := zw.Create("xray")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(fakeELF); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = zf.Close()

	extractedZip, err := extractBinaryToTempFile(context.Background(), "xray", "v1.0.0", zipPath, dir)
	if err != nil {
		t.Fatalf("extract xray zip failed: %v", err)
	}
	defer os.Remove(extractedZip)
	gotZip, err := os.ReadFile(extractedZip)
	if err != nil || !bytes.Equal(gotZip, fakeELF) {
		t.Fatalf("extracted xray mismatch: err=%v len=%d", err, len(gotZip))
	}

	// 2. sing-box tar.gz streaming extraction
	tgzPath := filepath.Join(dir, "sing-box.tar.gz")
	tf, err := os.Create(tgzPath)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(tf)
	tw := tar.NewWriter(gw)
	entryName := fmt.Sprintf("sing-box-1.0.0-linux-%s/sing-box", runtime.GOARCH)
	if err := tw.WriteHeader(&tar.Header{
		Name:     entryName,
		Mode:     0755,
		Size:     int64(len(fakeELF)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(fakeELF); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gw.Close()
	_ = tf.Close()

	extractedTgz, err := extractBinaryToTempFile(context.Background(), "sing-box", "v1.0.0", tgzPath, dir)
	if err != nil {
		t.Fatalf("extract sing-box tar.gz failed: %v", err)
	}
	defer os.Remove(extractedTgz)
	gotTgz, err := os.ReadFile(extractedTgz)
	if err != nil || !bytes.Equal(gotTgz, fakeELF) {
		t.Fatalf("extracted sing-box mismatch: err=%v len=%d", err, len(gotTgz))
	}
}
