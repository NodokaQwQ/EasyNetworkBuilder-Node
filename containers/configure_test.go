package containers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestBasicConfigValidation(t *testing.T) {
	for _, c := range []BasicConfig{
		{Networks: []string{"host"}}, {Networks: []string{"bridge", "bridge"}},
		{Networks: []string{"bridge"}, Ports: map[string][]PortBinding{"0/tcp": {{HostPort: "80"}}}},
		{Networks: []string{"bridge"}, Ports: map[string][]PortBinding{"80/tcp": {{HostIP: "not-ip", HostPort: "80"}}}},
		{Networks: []string{"bridge"}, Command: []string{"bad\x00"}},
	} {
		if validateBasicConfig(c) == nil {
			t.Fatalf("unsafe config accepted: %+v", c)
		}
	}
	if e := validateBasicConfig(BasicConfig{Networks: []string{"bridge"}, Command: []string{"nginx"}, Ports: map[string][]PortBinding{"80/tcp": {{HostIP: "127.0.0.1", HostPort: "8080"}}}}); e != nil {
		t.Fatal(e)
	}
}

func TestConfigureRetainsOriginalAndVolumeAndRecoversOnStartFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "start-failure"}[fail], func(t *testing.T) {
			calls := []string{}
			var create map[string]any
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.Method+" "+r.URL.Path)
				switch r.URL.Path {
				case "/containers/json":
					_, _ = w.Write([]byte(`[{"Id":"original"}]`))
				case "/containers/original/json":
					_, _ = w.Write([]byte(`{"Id":"original","Name":"/app","Image":"sha256:pinned","Config":{"Image":"app:tag","Env":["SECRET=local-only"],"Cmd":["old"]},"HostConfig":{"NetworkMode":"bridge","RestartPolicy":{"Name":"always"}},"State":{"Status":"running","Running":true},"Mounts":[{"Type":"volume","Name":"anonymous-original","Destination":"/data","RW":true}],"NetworkSettings":{"Networks":{"bridge":{"NetworkID":"net"}},"Ports":{}}}`))
				case "/networks/bridge":
					_, _ = w.Write([]byte(`{"Driver":"bridge"}`))
				case "/containers/create":
					_ = json.NewDecoder(r.Body).Decode(&create)
					_, _ = w.Write([]byte(`{"Id":"replacement"}`))
				case "/containers/replacement/start":
					if fail {
						w.WriteHeader(500)
					} else {
						_, _ = w.Write([]byte(`{}`))
					}
				default:
					_, _ = w.Write([]byte(`{}`))
				}
			}))
			defer s.Close()
			m := &Manager{Client: &http.Client{Transport: redirectTransport{http.DefaultTransport, s.URL}}, VersionDirectory: filepath.Join(t.TempDir(), "versions")}
			rows, e := m.Inventory(context.Background(), Policy{})
			if e != nil {
				t.Fatal(e)
			}
			payload, _ := json.Marshal(map[string]any{"id": "original", "digest": rows[0].ConfigDigest, "config": BasicConfig{Command: []string{"new"}, Networks: []string{"bridge"}, Ports: map[string][]PortBinding{}}})
			stale, _ := json.Marshal(map[string]any{"id": "original", "digest": "stale", "config": BasicConfig{Networks: []string{"bridge"}}})
			before := len(calls)
			if _, e := m.Execute(context.Background(), "container-configure", stale); e == nil {
				t.Fatal("drift accepted")
			}
			for _, call := range calls[before:] {
				if strings.HasPrefix(call, "POST") || strings.HasPrefix(call, "DELETE") {
					t.Fatal("drift mutated container")
				}
			}
			out, e := m.Execute(context.Background(), "container-configure", payload)
			if (e != nil) != fail {
				t.Fatal(e)
			}
			if create["Image"] != "sha256:pinned" {
				t.Fatal("mutable image tag reused")
			}
			host := create["HostConfig"].(map[string]any)
			mounts, _ := json.Marshal(host["Mounts"])
			if !strings.Contains(string(mounts), "anonymous-original") {
				t.Fatal("anonymous volume replaced", string(mounts))
			}
			if strings.Contains(string(out), "SECRET") {
				t.Fatal("secret returned")
			}
			joined := strings.Join(calls, "\n")
			if strings.Contains(joined, "DELETE /containers/original") {
				t.Fatal("original destroyed")
			}
			if fail && (!strings.Contains(joined, "DELETE /containers/replacement") || !strings.Contains(joined, "POST /containers/original/start") || !strings.Contains(joined, "POST /networks/bridge/connect")) {
				t.Fatal("recovery missing", joined)
			}
		})
	}
}

func TestConfigureRejectsDriftBeforeMutation(t *testing.T) {
	m, calls := fixtureManager(t)
	_, err := m.Execute(context.Background(), "container-configure", json.RawMessage(`{"id":"cccc","digest":"stale","config":{"command":[],"ports":{},"networks":["bridge"]}}`))
	if err == nil {
		t.Fatal("stale config accepted")
	}
	for _, c := range *calls {
		if strings.HasPrefix(c, "POST") || strings.HasPrefix(c, "DELETE") {
			t.Fatal("mutation before validation", c)
		}
	}
}

func TestForcedAndUserProtectionAndReadOnlyStats(t *testing.T) {
	m, _ := fixtureManager(t)
	rows, err := m.Inventory(context.Background(), Policy{ProtectedIDs: []string{"cccc"}})
	if err != nil {
		t.Fatal(err)
	}
	if !rows[0].ForcedProtected || !rows[1].ForcedProtected || rows[2].ForcedProtected || rows[2].Protected == "" {
		t.Fatal(rows)
	}
	if _, err = m.Execute(context.Background(), "container-stats", json.RawMessage(`{"id":"aaaa"}`)); err != nil {
		t.Fatal("read-only stats blocked", err)
	}
}
