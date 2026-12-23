package containers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPerContainerVersionsRotateAndZeroPreservesHistory(t *testing.T) {
	fail := false
	calls := []string{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		if strings.HasSuffix(r.URL.Path, "/json") {
			id := strings.Split(r.URL.Path, "/")[2]
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": id, "Name": "/" + id, "Image": "sha256:original", "Config": map[string]any{"Env": []string{"SECRET=private"}}, "State": map[string]bool{"Running": true}})
			return
		}
		if fail && strings.HasSuffix(r.URL.Path, "/restart") {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer s.Close()
	m := &Manager{Client: &http.Client{Transport: redirectTransport{http.DefaultTransport, s.URL}}, VersionDirectory: filepath.Join(t.TempDir(), "versions")}
	p := Policy{ContainerRetention: map[string]int{"name:app": 1, "name:cache": 3}}
	count := func(name string) int {
		entries, _ := os.ReadDir(filepath.Join(m.VersionDirectory, versionKey(name)))
		return len(entries)
	}
	for i := 0; i < 4; i++ {
		for _, name := range []string{"app", "cache"} {
			out, err := m.versionedContainerAction(context.Background(), Container{ID: name, Name: name}, "restart", p)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(out), "SECRET") || strings.Contains(string(out), "private") {
				t.Fatal("private inspect leaked")
			}
		}
	}
	if count("app") != 1 || count("cache") != 3 {
		t.Fatal("policies not independent", count("app"), count("cache"))
	}
	entries, _ := os.ReadDir(filepath.Join(m.VersionDirectory, versionKey("app")))
	path := filepath.Join(m.VersionDirectory, versionKey("app"), entries[0].Name())
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0600 {
		t.Fatal("version is not private")
	}
	data, err := readVersion(path)
	if err != nil || !strings.Contains(string(data), "SECRET=private") {
		t.Fatal("configuration not retained privately", err)
	}
	fail = true
	if _, err := m.versionedContainerAction(context.Background(), Container{ID: "app", Name: "app"}, "restart", p); err == nil {
		t.Fatal("failure ignored")
	}
	if count("app") != 2 {
		t.Fatal("failed operation pruned previous version")
	}
	fail = false
	p.ContainerRetention["name:app"] = 0
	before := len(calls)
	if _, err := m.versionedContainerAction(context.Background(), Container{ID: "app", Name: "app"}, "restart", p); err != nil {
		t.Fatal(err)
	}
	if count("app") != 2 || len(calls) != before+1 {
		t.Fatal("zero saved or deleted history")
	}
	for _, call := range calls {
		if strings.HasPrefix(call, "DELETE") && (!strings.Contains(call, "/images/enb-version-") || !strings.Contains(call, "force=false") || !strings.Contains(call, "noprune=true")) {
			t.Fatal("unsafe cleanup", call)
		}
	}
}

func TestVersionWriteFailureAndInvalidPolicyBlockMutation(t *testing.T) {
	m, calls := fixtureManager(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	m.VersionDirectory = filepath.Join(root, "file", "versions")
	if _, err := m.Execute(context.Background(), "container-start", json.RawMessage(`{"id":"cccc"}`)); err == nil {
		t.Fatal("write failure ignored")
	}
	if _, err := m.Execute(context.Background(), "container-start", json.RawMessage(`{"id":"cccc","policy":{"container_retention":{"name:app":101}}}`)); err == nil {
		t.Fatal("invalid count accepted")
	}
	for _, call := range *calls {
		if strings.HasPrefix(call, "POST") || strings.HasPrefix(call, "DELETE") {
			t.Fatal("mutation before durable version", call)
		}
	}
}

func TestVersionCleanupRefusesChangedRetainedContainer(t *testing.T) {
	deletes := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			deletes++
		}
		if strings.HasSuffix(r.URL.Path, "/json") {
			_, _ = w.Write([]byte(`{"Id":"app","Name":"/app","Image":"sha256:pinned","State":{"Running":true}}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer s.Close()
	m := &Manager{Client: &http.Client{Transport: redirectTransport{http.DefaultTransport, s.URL}}, VersionDirectory: filepath.Join(t.TempDir(), "versions")}
	p := Policy{}
	for i := 0; i < 2; i++ {
		saved, err := m.saveVersion(context.Background(), Container{ID: "app", Name: "app"}, "configure", p, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 && m.rotateVersions(context.Background(), saved, p) == nil {
			t.Fatal("running/renamed retained container was deleted")
		}
	}
	if deletes != 0 {
		t.Fatal("unsafe delete")
	}
}

func TestVersionCleanupRemovesOnlyStoppedDetachedOriginalWithoutVolumes(t *testing.T) {
	retained := false
	deletes := []string{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" {
			deletes = append(deletes, r.URL.RequestURI())
		}
		if strings.HasSuffix(r.URL.Path, "/json") {
			name := "/app"
			if retained {
				name = "/app-previous-fixture"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "app", "Name": name, "Image": "sha256:pinned", "State": map[string]bool{"Running": !retained}, "NetworkSettings": map[string]any{"Networks": map[string]any{}}})
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer s.Close()
	m := &Manager{Client: &http.Client{Transport: redirectTransport{http.DefaultTransport, s.URL}}, VersionDirectory: filepath.Join(t.TempDir(), "versions")}
	for i := 0; i < 2; i++ {
		saved, err := m.saveVersion(context.Background(), Container{ID: "app", Name: "app"}, "configure", Policy{}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			retained = true
			if err := m.rotateVersions(context.Background(), saved, Policy{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(deletes) != 2 || deletes[0] != "/containers/app?force=false&v=false" || !strings.HasPrefix(deletes[1], "/images/enb-version-") {
		t.Fatal("wrong retention cleanup", deletes)
	}
}
