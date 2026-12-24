package transport

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"sync"
	"testing"
)

func TestGzipBytesConcurrentPoolSafety(t *testing.T) {
	var wg sync.WaitGroup
	for g := 0; g < 32; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				want := []byte(fmt.Sprintf(`{"worker":%d,"iter":%d,"payload":"%s"}`, id, i, bytes.Repeat([]byte("enb"), 64)))
				compressed, err := GzipBytes(want)
				if err != nil {
					t.Errorf("GzipBytes failed: %v", err)
					return
				}
				zr, err := gzip.NewReader(bytes.NewReader(compressed))
				if err != nil {
					t.Errorf("gzip.NewReader failed: %v", err)
					return
				}
				got, err := io.ReadAll(zr)
				_ = zr.Close()
				if err != nil {
					t.Errorf("gunzip read failed: %v", err)
					return
				}
				if !bytes.Equal(got, want) {
					t.Errorf("round-trip mismatch for worker %d iter %d", id, i)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
