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

func fixtureManager(t *testing.T) (*Manager, *[]string) {
	t.Helper()
	calls := []string{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/containers/json":
			_, _ = w.Write([]byte(`[{"Id":"aaaa"},{"Id":"bbbb"},{"Id":"cccc"}]`))
		case "/containers/aaaa/json":
			_, _ = w.Write([]byte(`{"Id":"aaaa","Name":"/enb-node","Config":{"Image":"nodokaqwq/enb:node","Labels":null},"State":{"Status":"running"},"Mounts":[{"Type":"volume","Name":"control"}],"NetworkSettings":{"Networks":{"control-net":{"NetworkID":"net1"}}}}`))
		case "/containers/bbbb/json":
			_, _ = w.Write([]byte(`{"Id":"bbbb","Name":"/database","Config":{"Image":"db:1","Env":["SECRET=do-not-leak"]},"State":{"Status":"running","Health":{"Status":"healthy"}},"Mounts":[{"Type":"volume","Name":"control"}]}`))
		case "/containers/cccc/json":
			_, _ = w.Write([]byte(`{"Id":"cccc","Name":"/app","Image":"sha256:fixture","Config":{"Image":"app:1"},"State":{"Status":"exited"},"Mounts":[]}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(s.Close)
	client := s.Client()
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	client.Transport = redirectTransport{base, s.URL}
	return &Manager{Client: client, VersionDirectory: filepath.Join(t.TempDir(), "versions")}, &calls
}

type redirectTransport struct {
	base http.RoundTripper
	url  string
}

func (r redirectTransport) RoundTrip(q *http.Request) (*http.Response, error) {
	clone := q.Clone(q.Context())
	clone.URL.Scheme = "http"
	clone.URL.Host = strings.TrimPrefix(r.url, "http://")
	return r.base.RoundTrip(clone)
}

func TestInventoryProtectionPropagationAndNoSecrets(t *testing.T) {
	m, _ := fixtureManager(t)
	rows, e := m.Inventory(context.Background(), Policy{})
	if e != nil {
		t.Fatal(e)
	}
	if len(rows) != 3 || rows[0].Protected == "" || rows[1].Protected == "" || rows[2].Protected != "" || rows[0].Health != "none" {
		t.Fatalf("wrong inventory: %+v", rows)
	}
	b, _ := json.Marshal(rows)
	if strings.Contains(string(b), "SECRET") || strings.Contains(string(b), "do-not-leak") {
		t.Fatal("environment leaked")
	}
}

func TestComposeOperationCannotSmuggleAnotherAction(t *testing.T) {
	for _, q := range []struct{ operation, action string }{{"compose-create", "apply"}, {"compose-create", "read"}, {"compose", "create"}, {"compose", "down"}} {
		m, calls := fixtureManager(t)
		payload, _ := json.Marshal(map[string]string{"action": q.action})
		if _, err := m.Execute(context.Background(), q.operation, payload); err == nil {
			t.Fatal("accepted mismatched operation", q)
		}
		if len(*calls) != 0 {
			t.Fatal("mismatched action reached Docker")
		}
	}
	if validateComposeAction("compose-create", "create") != nil || validateComposeAction("compose", "apply") != nil {
		t.Fatal("valid action rejected")
	}
}

func TestDurableBackupIsExclusiveAndPrivate(t *testing.T) {
	dir := t.TempDir()
	id, err := writeComposeBackup(dir, []byte(`{"files":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, id+".json")
	s, err := os.Stat(p)
	if err != nil || s.Mode().Perm() != 0600 {
		t.Fatal("unsafe backup", s, err)
	}
	other, err := writeComposeBackup(dir, []byte(`{}`))
	if err != nil || other == id {
		t.Fatal("backup identity reused", err)
	}
}

func TestApplicationHTTPHealthCheck(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/failed" {
			w.WriteHeader(503)
		}
	}))
	defer s.Close()
	if checkHealthURL(context.Background(), s.URL) != nil {
		t.Fatal("healthy endpoint rejected")
	}
	if checkHealthURL(context.Background(), s.URL+"/failed") == nil {
		t.Fatal("unhealthy endpoint accepted")
	}
}

func TestResourceInventoryOmitsLabelsAndDriverSecrets(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/volumes":
			_, _ = w.Write([]byte(`{"Volumes":[{"Name":"data","Driver":"local","Options":{"password":"secret"},"Labels":{"credential":"secret"}}]}`))
		default:
			_, _ = w.Write([]byte(`[{"Id":"resource","Name":"app","RepoTags":["app:1"],"Labels":{"credential":"secret"}}]`))
		}
	}))
	defer s.Close()
	m := &Manager{Client: &http.Client{Transport: redirectTransport{http.DefaultTransport, s.URL}}}
	result, err := m.Execute(context.Background(), "resources", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(result), "secret") || strings.Contains(string(result), "Options") || strings.Contains(string(result), "Labels") {
		t.Fatal("resource metadata leaked")
	}
	if !strings.Contains(string(result), "data") {
		t.Fatal("resource identity omitted")
	}
}

func TestSelfImageUsesUniqueLocalTokenNotHostName(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/containers/json" {
			_, _ = w.Write([]byte(`[{"Id":"node"},{"Id":"app"}]`))
			return
		}
		if r.URL.Path == "/containers/node/json" {
			_, _ = w.Write([]byte(`{"Image":"sha256:immutable","Config":{"Env":["AGENT_TOKEN=fixture"]},"Mounts":[{"Type":"volume","Name":"node-data","Destination":"/app/nodemgt","RW":true}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"Image":"sha256:other","Config":{"Env":["AGENT_TOKEN=fixture"]}}`))
	}))
	defer s.Close()
	m := &Manager{Client: &http.Client{Transport: redirectTransport{http.DefaultTransport, s.URL}}, SelfToken: "fixture"}
	image, err := m.selfImage(context.Background())
	if err != nil || image != "sha256:immutable" {
		t.Fatal("Node image not resolved", image, err)
	}
	m.SelfToken = "wrong"
	if _, err := m.selfImage(context.Background()); err == nil {
		t.Fatal("unmatched identity accepted")
	}
}
func TestProtectedContainersAndReferencedResourcesNeverMutated(t *testing.T) {
	for _, q := range []struct{ action, id string }{{"container-stop", "aaaa"}, {"container-remove", "bbbb"}, {"volume-remove", "control"}, {"network-remove", "net1"}, {"network-remove", "host"}, {"container-stop", "../escape"}} {
		m, calls := fixtureManager(t)
		p, _ := json.Marshal(map[string]string{"id": q.id})
		if _, e := m.Execute(context.Background(), q.action, p); e == nil {
			t.Fatal("unsafe request accepted", q)
		}
		for _, c := range *calls {
			if strings.HasPrefix(c, "POST") || strings.HasPrefix(c, "DELETE") {
				t.Fatal("unsafe mutation", c)
			}
		}
	}
}
func TestUnprotectedContainerUsesEngineAPI(t *testing.T) {
	m, calls := fixtureManager(t)
	_, e := m.Execute(context.Background(), "container-start", json.RawMessage(`{"id":"cccc"}`))
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(strings.Join(*calls, "\n"), "POST /containers/cccc/start") {
		t.Fatal(*calls)
	}
}
func TestArbitraryAPIAndShellNotExposed(t *testing.T) {
	m, _ := fixtureManager(t)
	for _, action := range []string{"prune", "shell", "/containers/create", "container-create"} {
		if _, e := m.Execute(context.Background(), action, json.RawMessage(`{"id":"cccc"}`)); e == nil {
			t.Fatal(action)
		}
	}
}
func TestComposePathAndSensitiveSourceGuards(t *testing.T) {
	for _, dir := range []string{"/", "/etc/project", "/srv/a,source=/", "/root/enb/node", "relative"} {
		if validTarget(Target{Kind: "compose", Name: "app", Directory: dir, Files: []string{dir + "/compose.yaml"}}) == nil {
			t.Fatal(dir)
		}
	}
	if validTarget(Target{Kind: "compose", Name: "app", Directory: "/srv/app", Files: []string{"/outside/compose.yaml"}}) == nil {
		t.Fatal("external context accepted")
	}
	if e := validTarget(Target{Kind: "compose", Name: "app", Directory: "/srv/app", Files: []string{"/srv/app/compose.yaml"}}); e != nil {
		t.Fatal(e)
	}
}
func TestComposeProtectionRejectsHighImpactAndControlSharing(t *testing.T) {
	rows := []Container{{Protected: "control", Mounts: []Mount{{Type: "bind", Source: "/srv/control"}}, Networks: map[string]any{"control-net": nil}}}
	for _, source := range []string{
		`{"services":{"app":{"image":"nginx","privileged":true}}}`,
		`{"services":{"app":{"image":"nginx","volumes":[{"type":"bind","source":"/srv/control/data"}]}}}`,
		`{"services":{"app":{"image":"nginx","networks":{"shared":{}}}},"networks":{"shared":{"name":"control-net"}}}`,
		`{"services":{"app":{"image":"enb-head"}}}`,
	} {
		var doc map[string]any
		_ = json.Unmarshal([]byte(source), &doc)
		if protectedCompose(doc, rows) == nil {
			t.Fatal(source)
		}
	}
}
func TestSourceSymlinksRefusedAndAtomicModeRetained(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "compose.yaml")
	if e := os.WriteFile(p, []byte("old"), 0600); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(dir, "alias")
	if e := os.Symlink(p, link); e != nil {
		t.Fatal(e)
	}
	if _, e := readFile(link); e == nil {
		t.Fatal("symlink accepted")
	}
	if e := atomicFile(File{p, "new"}); e != nil {
		t.Fatal(e)
	}
	s, _ := os.Stat(p)
	if s.Mode().Perm() != 0600 {
		t.Fatal("mode changed")
	}
	f, _ := readFile(p)
	if f.Content != "new" {
		t.Fatal(f)
	}
}
