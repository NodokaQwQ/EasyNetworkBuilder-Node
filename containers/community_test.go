package containers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestCommunityDeployment(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/json" {
			t.Errorf("unexpected Engine request: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()
	manager := &Manager{Client: &http.Client{Transport: redirectTransport{http.DefaultTransport, server.URL}}}
	bin := t.TempDir()
	script := `#!/bin/sh
test -f "$PROJECT/compose.yaml" && test "$(cat "$PROJECT/Caddyfile")" = ':80' || exit 1
for arg in "$@"; do
  case "$arg" in
    config) echo '{"services":{"web":{"image":"caddy:2-alpine"}}}'; exit 0;;
    pull|up) test "$arg" != "$FAIL"; exit $?;;
  esac
done
exit 1
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, mode := range []string{"success", "existing", "pull", "up", "invalid-file"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "web")
			t.Setenv("PROJECT", dir)
			t.Setenv("FAIL", mode)
			raw, err := communityRequest([]byte(`{"project":"web","compose":"services: {}","files":{"Caddyfile":":80"}}`), Policy{})
			if err != nil {
				t.Fatal(err)
			}
			var q composeRequest
			if json.Unmarshal(raw, &q) != nil || q.Target.Directory != "/srv/compose-apps/web" {
				t.Fatal("incorrect project directory")
			}
			q.Target.Directory = dir
			q.Target.Files[0] = filepath.Join(dir, "compose.yaml")
			q.Files[0].Path = q.Target.Files[0]
			conf := filepath.Join(dir, "Caddyfile")
			if mode == "existing" {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(conf, []byte("old"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "invalid-file" {
				q.Templates["../other"] = "bad"
			}
			b, _ := json.Marshal(q)
			var out bytes.Buffer
			err = composeHelper(context.Background(), manager, bytes.NewReader(b), &out, root)
			data, _ := os.ReadFile(conf)
			switch mode {
			case "existing":
				if err == nil || string(data) != "old" {
					t.Fatal("existing project was not preserved")
				}
			case "pull", "invalid-file":
				if _, stat := os.Stat(dir); err == nil || !os.IsNotExist(stat) {
					t.Fatal("preflight failure left a project behind")
				}
			default:
				var result struct{ Failed bool }
				compose, _ := os.ReadFile(q.Files[0].Path)
				if err != nil || json.Unmarshal(out.Bytes(), &result) != nil || result.Failed != (mode == "up") || string(data) != ":80" || string(compose) != q.Files[0].Content {
					t.Fatalf("unexpected deployment result: %v, %s", err, out.String())
				}
			}
		})
	}
}
