// Package containers implements the explicitly enabled host Docker capability.
// Access to the Engine socket is root-equivalent; these guards prevent accidents,
// not a malicious administrator with Docker access.
package containers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
)

const limit = 1 << 20

var identity = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:@/+-]{0,255}$`)

type Manager struct {
	Client           *http.Client
	IgnoreID         string // Only the local short-lived Compose helper excludes itself.
	IgnoreHelpers    bool
	SelfToken        string // In-memory only, for identifying our Docker image under host networking.
	VersionDirectory string // Defaults to the persistent Node data directory; tests use an isolated directory.
}

func New() *Manager {
	return &Manager{Client: &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", "/var/run/docker.sock")
	}}}}
}

func (m *Manager) api(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	var input io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		input = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, "http://docker"+path, input)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	resp, err := m.Client.Do(r)
	if err != nil {
		return nil, errors.New("host Docker socket unavailable")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(b) > limit {
		return nil, errors.New("Docker result exceeds limit")
	}
	if resp.StatusCode >= 300 {
		return nil, errors.New("Docker operation rejected; inspect host state before retrying")
	}
	if len(b) == 0 {
		b = []byte(`{}`)
	}
	return b, nil
}

type Container struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Image           string         `json:"image"`
	State           string         `json:"state"`
	Health          string         `json:"health"`
	Project         string         `json:"project"`
	Service         string         `json:"service"`
	Directory       string         `json:"directory"`
	ConfigFiles     string         `json:"config_files"`
	EnvironmentFile string         `json:"environment_file"`
	Protected       string         `json:"protected"`
	Mounts          []Mount        `json:"mounts"`
	Networks        map[string]any `json:"networks"`
	Ports           map[string]any `json:"ports"`
	Command         []string       `json:"command"`
	Entrypoint      []string       `json:"entrypoint"`
	WorkingDir      string         `json:"working_dir"`
	SizeRW          *int64         `json:"size_rw"`
	ForcedProtected bool           `json:"forced_protected"`
	ConfigDigest    string         `json:"config_digest"`
	Metrics         *Metrics       `json:"metrics,omitempty"`
}
type Mount struct {
	Type        string
	Name        string
	Source      string
	Destination string
	RW          bool
}
type Policy struct {
	ProtectedIDs       []string       `json:"protected_ids"`
	ForcedIDs          []string       `json:"forced_ids"`
	ProtectedNames     []string       `json:"protected_names"`
	ContainerRetention map[string]int `json:"container_retention"`
}

func (m *Manager) Inventory(ctx context.Context, policy Policy) ([]Container, error) {
	b, err := m.api(ctx, "GET", "/containers/json?all=1", nil)
	if err != nil {
		return nil, err
	}
	var list []struct {
		ID string `json:"Id"`
	}
	if json.Unmarshal(b, &list) != nil || len(list) > 1000 {
		return nil, errors.New("invalid Docker inventory")
	}
	rows := []Container{}
	for _, item := range list {
		if m.IgnoreID != "" && strings.HasPrefix(item.ID, m.IgnoreID) {
			continue
		}
		b, err = m.api(ctx, "GET", "/containers/"+item.ID+"/json?size=true", nil)
		if err != nil {
			return nil, err
		}
		var d struct {
			ID     string `json:"Id"`
			Name   string
			Config struct {
				Image      string
				Labels     map[string]string
				Cmd        []string
				Entrypoint []string
				WorkingDir string
				Env        []string
			}
			State struct {
				Status string
				Health *struct{ Status string }
			}
			Mounts          []Mount
			SizeRw          *int64
			NetworkSettings struct {
				Networks map[string]any
				Ports    map[string]any
			}
		}
		if json.Unmarshal(b, &d) != nil {
			return nil, errors.New("invalid Docker inspect")
		}
		if m.IgnoreHelpers && d.Config.Labels["io.enb.component"] == "container-helper" {
			continue
		}
		labels := d.Config.Labels
		health := "none"
		if d.State.Health != nil {
			health = d.State.Health.Status
		}
		c := Container{ID: d.ID, Name: strings.TrimPrefix(d.Name, "/"), Image: d.Config.Image, State: d.State.Status, Health: health, Project: labels["com.docker.compose.project"], Service: labels["com.docker.compose.service"], Directory: labels["com.docker.compose.project.working_dir"], ConfigFiles: labels["com.docker.compose.project.config_files"], EnvironmentFile: labels["com.docker.compose.project.environment_file"], Mounts: d.Mounts, Networks: d.NetworkSettings.Networks, Ports: d.NetworkSettings.Ports, Command: d.Config.Cmd, Entrypoint: d.Config.Entrypoint, WorkingDir: d.Config.WorkingDir, SizeRW: d.SizeRw}
		text := strings.ToLower(c.Name + " " + c.Image + " " + c.Project + " " + c.Directory)
		if labels["io.enb.component"] != "" {
			c.Protected = "registered ENB component"
		}
		if m.SelfToken != "" {
			for _, env := range d.Config.Env {
				if env == "AGENT_TOKEN="+m.SelfToken {
					c.Protected = "local ENB Node"
				}
			}
		}
		for _, word := range []string{"enb", "easytier", "lite-plus", "komari"} {
			if strings.Contains(text, word) {
				c.Protected = "management component"
			}
		}
		for _, id := range policy.ForcedIDs {
			if id == c.ID {
				c.Protected = "registered control component"
			}
		}
		for _, mount := range c.Mounts {
			if mount.Source == "/" || strings.Contains(mount.Source, "docker.sock") || strings.HasPrefix(mount.Source, "/etc") || strings.HasPrefix(mount.Source, "/proc") || strings.HasPrefix(mount.Source, "/sys") || strings.Contains(mount.Source, "/enb/") {
				c.Protected = "sensitive host mount"
			}
		}
		if _, ok := c.Ports["25774/tcp"]; ok {
			c.Protected = "possible panel control endpoint"
		}
		c.ForcedProtected = c.Protected != ""
		for _, id := range policy.ProtectedIDs {
			if id == c.ID && c.Protected == "" {
				c.Protected = "explicit protection"
			}
		}
		for _, name := range policy.ProtectedNames {
			if name == c.Name && c.Protected == "" {
				c.Protected = "explicit protection"
			}
		}
		c.ConfigDigest = inspectConfigurationDigest(b, c)
		rows = append(rows, c)
	}
	for changed := true; changed; {
		changed = false
		for i := range rows {
			if rows[i].Protected != "" {
				continue
			}
			for _, other := range rows {
				if other.Protected == "" {
					continue
				}
				shared := rows[i].Project != "" && rows[i].Project == other.Project
				for _, a := range rows[i].Mounts {
					for _, b := range other.Mounts {
						if a.Type == "volume" && a.Name != "" && a.Name == b.Name || a.Type == "bind" && b.Type == "bind" && (a.Source == b.Source || strings.HasPrefix(a.Source, b.Source+"/") || strings.HasPrefix(b.Source, a.Source+"/")) {
							shared = true
						}
					}
				}
				if shared {
					rows[i].Protected = "shared management project/storage"
					rows[i].ForcedProtected = true
					changed = true
					break
				}
			}
		}
	}
	return rows, nil
}

func encode(v any) (json.RawMessage, error) { b, e := json.Marshal(v); return b, e }

// Execute exposes only named operations; no caller-selected URL, shell or script.
func (m *Manager) Execute(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	var q struct {
		ID     string          `json:"id"`
		Name   string          `json:"name"`
		Policy Policy          `json:"policy"`
		Target json.RawMessage `json:"target"`
		Action string          `json:"action"`
		Config map[string]any  `json:"config"`
		Files  json.RawMessage `json:"files"`
		Digest string          `json:"digest"`
		Backup string          `json:"backup"`
	}
	if json.Unmarshal(payload, &q) != nil {
		return nil, errors.New("invalid container request")
	}
	if err := validateRetention(q.Policy); err != nil {
		return nil, err
	}
	if action == "inventory" {
		rows, e := m.Inventory(ctx, q.Policy)
		if e != nil {
			return nil, e
		}
		m.inventoryMetrics(ctx, rows)
		return encode(rows)
	}
	if action == "community-deploy" {
		request, err := communityRequest(payload, q.Policy)
		if err != nil {
			return nil, err
		}
		return m.compose(ctx, request)
	}
	if action == "compose" || action == "compose-create" {
		if err := validateComposeAction(action, q.Action); err != nil {
			return nil, err
		}
		return m.compose(ctx, payload)
	}
	if action == "resources" {
		out := map[string]any{}
		for name, path := range map[string]string{"images": "/images/json", "networks": "/networks", "volumes": "/volumes"} {
			b, e := m.api(ctx, "GET", path, nil)
			if e != nil {
				return nil, e
			}
			// Labels and volume driver options can contain credentials; return
			// only the fields needed for the resource picker.
			type resource struct {
				ID       string   `json:"Id,omitempty"`
				Name     string   `json:"Name,omitempty"`
				RepoTags []string `json:"RepoTags,omitempty"`
				Size     int64    `json:"Size,omitempty"`
				Driver   string   `json:"Driver,omitempty"`
			}
			if name == "volumes" {
				var v struct {
					Volumes []resource `json:"Volumes"`
				}
				if json.Unmarshal(b, &v) != nil {
					return nil, errors.New("invalid volume inventory")
				}
				out[name] = v
			} else {
				var v []resource
				if json.Unmarshal(b, &v) != nil {
					return nil, errors.New("invalid resource inventory")
				}
				out[name] = v
			}
		}
		return encode(out)
	}
	if action == "image-pull" {
		if !identity.MatchString(q.Name) {
			return nil, errors.New("invalid image reference")
		}
		b, e := command(ctx, "docker", "pull", q.Name)
		if e != nil {
			return nil, e
		}
		return encode(map[string]string{"output": string(b)})
	}
	if action == "network-create" || action == "volume-create" {
		if !identity.MatchString(q.Name) || strings.ContainsAny(q.Name, "/:@+") {
			return nil, errors.New("invalid resource name")
		}
		lower := strings.ToLower(q.Name)
		for _, word := range []string{"enb", "easytier", "lite-plus", "komari"} {
			if strings.Contains(lower, word) {
				return nil, errors.New("protected resource name")
			}
		}
		if action == "network-create" {
			return m.api(ctx, "POST", "/networks/create", map[string]any{"Name": q.Name, "Driver": "bridge"})
		}
		return m.api(ctx, "POST", "/volumes/create", map[string]any{"Name": q.Name, "Driver": "local"})
	}
	if action == "container-create" {
		// Creation is through a declarative Compose project, not an unfiltered
		// Engine HostConfig proxy (which would bypass control-resource guards).
		return nil, errors.New("create containers with a Compose project")
	}
	if !identity.MatchString(q.ID) || strings.Contains(q.ID, "/") {
		return nil, errors.New("invalid resource identity")
	}
	rows, err := m.Inventory(ctx, q.Policy)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(action, "container-") {
		var found *Container
		for i := range rows {
			if rows[i].ID == q.ID {
				found = &rows[i]
				break
			}
		}
		if found == nil {
			return nil, errors.New("container disappeared")
		}
		suffix := strings.TrimPrefix(action, "container-")
		if suffix == "stats" {
			return m.api(ctx, "GET", "/containers/"+q.ID+"/stats?stream=false", nil)
		}
		if found.Protected != "" {
			return nil, errors.New("protected management resource")
		}
		switch suffix {
		case "configure":
			return m.configure(ctx, *found, payload)
		case "compose-read", "compose-validate", "compose-apply":
			return m.containerCompose(ctx, *found, suffix, payload)
		case "exec":
			var request struct {
				Command []string `json:"command"`
			}
			if json.Unmarshal(payload, &request) != nil || len(request.Command) == 0 || len(request.Command) > 64 {
				return nil, errors.New("command argv required")
			}
			for _, arg := range request.Command {
				if len(arg) > 4096 || strings.ContainsRune(arg, 0) {
					return nil, errors.New("invalid command argument")
				}
			}
			args := append([]string{"exec", q.ID}, request.Command...)
			b, e := command(ctx, "docker", args...)
			if e != nil {
				return nil, e
			}
			return encode(map[string]string{"output": string(b)})
		case "start", "stop", "restart", "pause", "unpause":
			return m.versionedContainerAction(ctx, *found, suffix, q.Policy)
		case "remove":
			return m.versionedContainerAction(ctx, *found, suffix, q.Policy)
		case "logs":
			b, e := command(ctx, "docker", "logs", "--tail", "200", q.ID)
			if e != nil {
				return nil, e
			}
			return encode(map[string]string{"output": string(b)})
		default:
			return nil, errors.New("unsupported container action")
		}
	}
	// Resource deletion never forces and never prunes. Refuse resources referenced
	// by ANY container, including stopped containers and protected components.
	switch action {
	case "image-remove":
		for _, c := range rows {
			b, e := m.api(ctx, "GET", "/containers/"+c.ID+"/json", nil)
			if e != nil {
				return nil, e
			}
			var d struct{ Image string }
			_ = json.Unmarshal(b, &d)
			if d.Image == q.ID || c.Image == q.ID {
				return nil, errors.New("image is referenced by a container")
			}
		}
		return m.api(ctx, "DELETE", "/images/"+url.PathEscape(q.ID)+"?force=false", nil)
	case "network-remove":
		if q.ID == "host" || q.ID == "bridge" || q.ID == "none" {
			return nil, errors.New("built-in network")
		}
		for _, c := range rows {
			for name, value := range c.Networks {
				v, _ := value.(map[string]any)
				if name == q.ID || v["NetworkID"] == q.ID {
					return nil, errors.New("network is referenced")
				}
			}
		}
		return m.api(ctx, "DELETE", "/networks/"+q.ID, nil)
	case "volume-remove":
		for _, c := range rows {
			for _, v := range c.Mounts {
				if v.Name == q.ID {
					return nil, errors.New("volume is referenced")
				}
			}
		}
		return m.api(ctx, "DELETE", "/volumes/"+q.ID+"?force=false", nil)
	}
	return nil, errors.New("unsupported container operation")
}

func validateComposeAction(operation, action string) error {
	if operation == "compose-create" {
		if action == "create" {
			return nil
		}
	} else if operation == "compose" {
		switch action {
		case "read", "validate", "logs", "backup-read", "apply", "start", "stop", "restart":
			return nil
		}
	}
	return errors.New("Compose operation and action do not match")
}

type bounded struct {
	bytes.Buffer
	overflow bool
}

func (b *bounded) Write(p []byte) (int, error) {
	n := len(p)
	if b.Len()+n > limit {
		b.overflow = true
		return 0, errors.New("output limit")
	}
	return b.Buffer.Write(p)
}
func command(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out := &bounded{}
	cmd.Stdout = out
	cmd.Stderr = out
	err := cmd.Run()
	if err != nil || out.overflow {
		return nil, errors.New("container command failed; inspect state before retrying")
	}
	return out.Bytes(), nil
}

// Host project sources are mounted at their ORIGINAL absolute paths into a
// short-lived local helper, so relative Compose bind sources retain host meaning.
// No host root mount or privileged container is needed.
func (m *Manager) compose(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
	return m.runCompose(ctx, payload)
}
