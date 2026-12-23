package containers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Exercises actual helper source transactions with an isolated CLI and Engine
// fixture. This is not real Docker acceptance.
func TestComposeHelperTransactions(t *testing.T) {
	for _, mode := range []string{"apply", "drift", "up-failed", "create-existing", "create"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "compose.yaml")
			before := "services:\n  app:\n    image: nginx:old\n"
			after := strings.ReplaceAll(before, "nginx:old", "nginx:new")
			if mode != "create" {
				if err := os.WriteFile(file, []byte(before), 0600); err != nil {
					t.Fatal(err)
				}
			}
			bin := t.TempDir()
			script := `#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    config) echo '{"services":{"app":{"image":"nginx:alpine"}}}'; exit 0;;
    up) test "$FIXTURE_MODE" != up-failed; exit $?;;
  esac
done
exit 0
`
			if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("FIXTURE_MODE", mode)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/containers/json" {
					if mode == "create" || mode == "create-existing" {
						_, _ = w.Write([]byte(`[]`))
					} else {
						_, _ = w.Write([]byte(`[{"Id":"fixture"}]`))
					}
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"Id": "fixture", "Name": "/app", "Image": "sha256:pinned", "Config": map[string]any{"Image": "nginx:old", "Labels": map[string]string{"com.docker.compose.project": "app", "com.docker.compose.project.working_dir": dir, "com.docker.compose.project.config_files": file}}, "State": map[string]string{"Status": "running"}})
			}))
			defer server.Close()
			manager := &Manager{Client: &http.Client{Transport: redirectTransport{http.DefaultTransport, server.URL}}, VersionDirectory: filepath.Join(t.TempDir(), "versions")}
			q := composeRequest{Target: Target{ID: "target", Kind: "compose", Name: "app", Directory: dir, Files: []string{file}}, Action: "read"}
			invoke := func() (map[string]any, error) {
				b, _ := json.Marshal(q)
				var output bytes.Buffer
				err := composeHelper(context.Background(), manager, bytes.NewReader(b), &output, communityRoot)
				var result map[string]any
				_ = json.Unmarshal(output.Bytes(), &result)
				return result, err
			}
			if mode == "create" || mode == "create-existing" {
				q.Action = "create"
			} else {
				result, err := invoke()
				if err != nil {
					t.Fatal(err)
				}
				q.Digest = result["digest"].(string)
				q.Action = "apply"
			}
			q.Files = []File{{Path: file, Content: after}}
			if mode == "drift" {
				_ = os.WriteFile(file, []byte(before+"# external change\n"), 0600)
			}
			result, err := invoke()
			if mode == "drift" || mode == "create-existing" {
				if err == nil {
					t.Fatal("unsafe transaction accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			current, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			want := after
			if mode == "up-failed" {
				want = before
				if result["failed"] != true {
					t.Fatal("failure not returned")
				}
			}
			if string(current) != want {
				t.Fatalf("wrong source after %s: %s", mode, current)
			}
			id, _ := result["backup_id"].(string)
			if mode == "create" {
				if id != "" {
					t.Fatal("new container has no previous version")
				}
				return
			}
			if id == "" {
				t.Fatal("backup omitted")
			}
			if _, err := os.Stat(filepath.Join(manager.VersionDirectory, versionKey("app"), id+".json")); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, ".enb-node-compose.lock")); !os.IsNotExist(err) {
				t.Fatal("lock retained after completed helper")
			}
		})
	}
}

func TestComposeVersionsUseEachContainerPolicyAndKeepEnvironmentPrivate(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(file, []byte("services:\n  web:\n    image: app:old\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET=local-environment\n"), 0600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := `#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    config) echo '{"services":{"web":{"image":"app:old"},"cache":{"image":"cache:old"}}}'; exit 0;;
  esac
done
exit 0
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/containers/json" {
			_, _ = w.Write([]byte(`[{"Id":"web"},{"Id":"cache"}]`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/json") {
			id := strings.Split(r.URL.Path, "/")[2]
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": id, "Name": "/" + id, "Image": "sha256:old", "Config": map[string]any{"Image": id + ":old", "Labels": map[string]string{"com.docker.compose.project": "app", "com.docker.compose.project.working_dir": dir, "com.docker.compose.project.config_files": file}}, "State": map[string]string{"Status": "running"}})
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer s.Close()
	m := &Manager{Client: &http.Client{Transport: redirectTransport{http.DefaultTransport, s.URL}}, VersionDirectory: filepath.Join(t.TempDir(), "versions")}
	q := composeRequest{Target: Target{ID: "app", Kind: "compose", Name: "app", Directory: dir, Files: []string{file}}, Action: "read", Policy: Policy{ContainerRetention: map[string]int{"name:web": 1, "name:cache": 3}}}
	invoke := func() map[string]any {
		b, _ := json.Marshal(q)
		var output bytes.Buffer
		if err := composeHelper(context.Background(), m, bytes.NewReader(b), &output, communityRoot); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(output.String(), "local-environment") {
			t.Fatal("environment leaked")
		}
		var result map[string]any
		_ = json.Unmarshal(output.Bytes(), &result)
		return result
	}
	q.Digest = invoke()["digest"].(string)
	q.Action = "apply"
	for i := 0; i < 4; i++ {
		invoke()
	}
	for name, want := range map[string]int{"web": 1, "cache": 3} {
		entries, err := os.ReadDir(filepath.Join(m.VersionDirectory, versionKey(name)))
		if err != nil || len(entries) != want {
			t.Fatal("wrong independent count", name, len(entries), err)
		}
		b, err := readVersion(filepath.Join(m.VersionDirectory, versionKey(name), entries[0].Name()))
		if err != nil || !strings.Contains(string(b), "local-environment") || !strings.Contains(string(b), "compose.yaml") {
			t.Fatal("missing private source/env", err)
		}
	}
	q.Policy.ContainerRetention["name:web"] = 0
	invoke()
	entries, _ := os.ReadDir(filepath.Join(m.VersionDirectory, versionKey("web")))
	if len(entries) != 1 {
		t.Fatal("disabling deleted historical version")
	}
}
