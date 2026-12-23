package containers

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type File struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}
type Target struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Name      string   `json:"name"`
	Directory string   `json:"directory"`
	Files     []string `json:"files"`
	EnvFiles  []string `json:"env_files"`
	HealthURL string   `json:"health_url"`
}
type composeRequest struct {
	Target    Target            `json:"target"`
	Action    string            `json:"action"`
	Digest    string            `json:"digest"`
	Files     []File            `json:"files"`
	Backup    string            `json:"backup"`
	Policy    Policy            `json:"policy"`
	Templates map[string]string `json:"templates,omitempty"`
}

func validTarget(t Target) error {
	if t.HealthURL != "" {
		u, err := url.Parse(t.HealthURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("invalid HTTP(S) health URL")
		}
	}
	if t.Kind != "compose" || !identity.MatchString(t.Name) || strings.ContainsAny(t.Name, "/:@+") || !filepath.IsAbs(t.Directory) || filepath.Clean(t.Directory) != t.Directory || t.Directory == "/" || strings.ContainsAny(t.Directory, ",\x00\r\n") || len(t.Files) == 0 || len(t.Files) > 8 || len(t.EnvFiles) > 8 {
		return errors.New("invalid Compose target")
	}
	for _, prefix := range []string{"/etc", "/proc", "/sys", "/dev", "/run", "/var/run", "/var/lib/docker", "/app"} {
		if t.Directory == prefix || strings.HasPrefix(t.Directory, prefix+"/") {
			return errors.New("sensitive project directory")
		}
	}
	if strings.Contains(t.Directory+"/", "/enb/") {
		return errors.New("management project directory")
	}
	for _, p := range append(append([]string{}, t.Files...), t.EnvFiles...) {
		if !strings.HasPrefix(p, t.Directory+"/") || filepath.Clean(p) != p || strings.ContainsAny(p, "\x00\r\n") {
			return errors.New("Compose sources must be inside the explicitly managed project directory")
		}
	}
	return nil
}

func (m *Manager) runCompose(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
	var q composeRequest
	if json.Unmarshal(payload, &q) != nil {
		return nil, errors.New("invalid Compose request")
	}
	if err := validTarget(q.Target); err != nil {
		return nil, err
	}
	// Determine our immutable image from the local Engine, never trust a Head-
	// supplied helper image, host path mapping or executable.
	image, storage, err := m.selfRuntime(ctx)
	if err != nil {
		return nil, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	name := "enb-container-helper-" + hex.EncodeToString(nonce[:])
	args := []string{"run", "--rm", "--name", name, "-i", "--pull", "never", "--network", "host", "--label", "io.enb.component=container-helper", "--mount", "type=bind,source=/var/run/docker.sock,target=/var/run/docker.sock"}
	if q.Action == "community-create" {
		// Docker creates only the fixed base. The helper atomically claims a new subdirectory.
		args = append(args, "--volume", communityRoot+":"+communityRoot)
	} else {
		args = append(args, "--mount", "type=bind,source="+q.Target.Directory+",target="+q.Target.Directory)
	}
	args = append(args, "--mount", storage, "--entrypoint", "/app/node", image, "host-compose-helper")
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = m.api(cleanup, "DELETE", "/containers/"+name+"?force=true&v=false", nil)
	}()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = bytes.NewReader(payload)
	out := &bounded{}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	if cmd.Run() != nil || out.overflow {
		return nil, errors.New("Compose helper failed; verify project sources and host state before retrying")
	}
	if !json.Valid(out.Bytes()) {
		return nil, errors.New("invalid Compose result")
	}
	return json.RawMessage(out.Bytes()), nil
}

func (m *Manager) selfImage(ctx context.Context) (string, error) {
	image, _, err := m.selfRuntime(ctx)
	return image, err
}

func (m *Manager) selfRuntime(ctx context.Context) (string, string, error) {
	// Host network containers need not have a container-ID hostname. Match the
	// explicit Node token locally, never return Env or send it to Docker argv.
	if m.SelfToken == "" {
		return "", "", errors.New("Node identity unavailable")
	}
	b, e := m.api(ctx, "GET", "/containers/json?all=0", nil)
	if e != nil {
		return "", "", e
	}
	var list []struct {
		ID string `json:"Id"`
	}
	if json.Unmarshal(b, &list) != nil {
		return "", "", errors.New("invalid Node inventory")
	}
	image := ""
	storage := ""
	count := 0
	for _, c := range list {
		b, e = m.api(ctx, "GET", "/containers/"+c.ID+"/json", nil)
		if e != nil {
			return "", "", e
		}
		var d struct {
			Image  string
			Config struct {
				Env    []string
				Labels map[string]string
			}
			Mounts []Mount
		}
		if json.Unmarshal(b, &d) != nil {
			continue
		}
		node := false
		mount := ""
		for _, v := range d.Mounts {
			if v.Destination == "/app/nodemgt" {
				node = true
				if v.Type == "bind" && filepath.IsAbs(v.Source) && !strings.ContainsAny(v.Source, ",\x00\r\n") && v.RW {
					mount = "type=bind,source=" + v.Source + ",target=/app/nodemgt"
				} else if v.Type == "volume" && identity.MatchString(v.Name) && !strings.ContainsAny(v.Name, "/:@+") && v.RW {
					mount = "type=volume,source=" + v.Name + ",target=/app/nodemgt"
				}
			}
		}
		if !node {
			continue
		}
		for _, v := range d.Config.Env {
			if v == "AGENT_TOKEN="+m.SelfToken {
				image = d.Image
				storage = mount
				count++
				break
			}
		}
	}
	if count != 1 || !strings.HasPrefix(image, "sha256:") {
		return "", "", errors.New("unique Docker Node identity required (AGENT_TOKEN env and /app/nodemgt mount)")
	}
	if storage == "" {
		return "", "", errors.New("writable Node data mount required for persistent container versions")
	}
	return image, storage, nil
}

func regular(p string) error {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return errors.New("canonical path required")
	}
	for part := p; part != "/"; part = filepath.Dir(part) {
		s, e := os.Lstat(part)
		if e != nil {
			return e
		}
		if s.Mode()&os.ModeSymlink != 0 {
			return errors.New("symlink source refused")
		}
	}
	s, e := os.Stat(p)
	if e != nil || !s.Mode().IsRegular() {
		return errors.New("regular file required")
	}
	return nil
}
func readFile(p string) (File, error) {
	if e := regular(p); e != nil {
		return File{}, e
	}
	f, e := os.Open(p)
	if e != nil {
		return File{}, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 256<<10+1))
	if e != nil || len(b) > 256<<10 {
		return File{}, errors.New("source too large")
	}
	return File{p, string(b)}, nil
}
func atomicFile(f File) error {
	if e := regular(f.Path); e != nil {
		return e
	}
	s, e := os.Stat(f.Path)
	if e != nil {
		return e
	}
	tmp, e := os.CreateTemp(filepath.Dir(f.Path), ".enb-write-*")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	if e = tmp.Chmod(s.Mode().Perm()); e == nil {
		e = retainOwner(tmp, s)
	}
	if e == nil {
		_, e = tmp.WriteString(f.Content)
	}
	if e == nil {
		e = tmp.Sync()
	}
	ce := tmp.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if e = os.Rename(tmp.Name(), f.Path); e != nil {
		return e
	}
	return syncDirectory(filepath.Dir(f.Path))
}

func syncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func writeComposeBackup(directory string, data []byte) (string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(nonce[:])
	f, err := os.OpenFile(filepath.Join(directory, id+".json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = syncDirectory(directory)
	}
	return id, err
}

func checkHealthURL(ctx context.Context, address string) error {
	if address == "" {
		return nil
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("application HTTP health check failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return errors.New("application HTTP health check failed")
	}
	return nil
}
func composeArgs(t Target, files []File) ([]string, func(), error) {
	a := []string{"compose", "--project-directory", t.Directory, "-p", t.Name}
	for _, f := range t.EnvFiles {
		a = append(a, "--env-file", f)
	}
	temps := []string{}
	cleanup := func() {
		for _, p := range temps {
			_ = os.Remove(p)
		}
	}
	for _, p := range t.Files {
		actual := p
		for _, candidate := range files {
			if candidate.Path == p {
				tmp, e := os.CreateTemp(filepath.Dir(p), ".enb-candidate-*")
				if e != nil {
					cleanup()
					return nil, func() {}, e
				}
				temps = append(temps, tmp.Name())
				_, e = tmp.WriteString(candidate.Content)
				tmp.Close()
				if e != nil {
					cleanup()
					return nil, func() {}, e
				}
				actual = tmp.Name()
			}
		}
		a = append(a, "-f", actual)
	}
	return a, cleanup, nil
}

func protectedCompose(doc map[string]any, rows []Container) error {
	services, _ := doc["services"].(map[string]any)
	if len(services) == 0 || doc["include"] != nil || doc["secrets"] != nil || doc["configs"] != nil {
		return errors.New("external/empty Compose project")
	}
	for name, value := range services {
		s, _ := value.(map[string]any)
		text := strings.ToLower(name + " " + stringValue(s["image"]) + " " + stringValue(s["container_name"]))
		for _, word := range []string{"enb", "easytier", "lite-plus", "komari"} {
			if strings.Contains(text, word) {
				return errors.New("protected component")
			}
		}
		for _, key := range []string{"build", "privileged", "pid", "ipc", "uts", "cgroup", "network_mode", "devices", "volumes_from", "cap_add", "use_api_socket", "extends", "develop", "post_start", "pre_stop", "profiles", "secrets", "configs"} {
			if v := s[key]; v != nil && v != false && v != "" {
				return errors.New("high-impact or external Compose configuration requires CLI")
			}
		}
		mounts, _ := s["volumes"].([]any)
		for _, mount := range mounts {
			v, _ := mount.(map[string]any)
			source := stringValue(v["source"])
			if v["type"] == "bind" {
				if resolved, e := filepath.EvalSymlinks(source); e == nil {
					source = resolved
				}
				for _, prefix := range []string{"/etc", "/proc", "/sys", "/dev", "/run", "/var/run", "/var/lib/docker"} {
					if source == prefix || strings.HasPrefix(source, prefix+"/") {
						return errors.New("sensitive host mount")
					}
				}
				if source == "/" || strings.Contains(source, "docker.sock") || strings.Contains(source, "/enb/") {
					return errors.New("sensitive host mount")
				}
			}
			if v["type"] == "volume" {
				volumes, _ := doc["volumes"].(map[string]any)
				spec, _ := volumes[source].(map[string]any)
				if opts, ok := spec["driver_opts"].(map[string]any); ok && len(opts) > 0 {
					return errors.New("host-backed volume requires CLI")
				}
			}
			for _, c := range rows {
				if c.Protected == "" {
					continue
				}
				for _, other := range c.Mounts {
					if v["type"] == "bind" && other.Type == "bind" && (source == other.Source || strings.HasPrefix(source, other.Source+"/") || strings.HasPrefix(other.Source, source+"/")) {
						return errors.New("shared protected storage")
					}
					if v["type"] == "volume" {
						volumes, _ := doc["volumes"].(map[string]any)
						spec, _ := volumes[source].(map[string]any)
						if stringValue(spec["name"]) == other.Name && other.Name != "" {
							return errors.New("protected volume")
						}
					}
				}
			}
		}
		nets, _ := s["networks"].(map[string]any)
		defs, _ := doc["networks"].(map[string]any)
		for name := range nets {
			spec, _ := defs[name].(map[string]any)
			actual := stringValue(spec["name"])
			for _, c := range rows {
				if c.Protected != "" {
					if _, ok := c.Networks[actual]; ok {
						return errors.New("protected network")
					}
				}
			}
		}
	}
	return nil
}
func stringValue(v any) string { s, _ := v.(string); return s }

// ComposeHelper runs only in a short-lived local container. It independently
// refreshes inventory, validates protection and refuses source drift before writes.
func ComposeHelper(in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	return composeHelper(ctx, New(), in, out, communityRoot)
}

func composeHelper(ctx context.Context, manager *Manager, in io.Reader, out io.Writer, appsDir string) error {
	var q composeRequest
	if json.NewDecoder(io.LimitReader(in, limit)).Decode(&q) != nil {
		return errors.New("invalid request")
	}
	if err := validateRetention(q.Policy); err != nil {
		return err
	}
	t := q.Target
	if e := validTarget(t); e != nil {
		return e
	}
	manager.IgnoreHelpers = true
	rows, e := manager.Inventory(ctx, q.Policy)
	if e != nil {
		return e
	}
	found := false
	for _, c := range rows {
		if c.Project != t.Name {
			continue
		}
		found = true
		if c.Protected != "" || c.Directory != t.Directory || c.ConfigFiles != strings.Join(t.Files, ",") || c.EnvironmentFile != "" && c.EnvironmentFile != strings.Join(t.EnvFiles, ",") {
			return errors.New("project protected or context changed")
		}
	}
	community := q.Action == "community-create"
	creating := q.Action == "create" || community
	if creating && found {
		return errors.New("project already exists; explicitly adopt it instead")
	}
	if !found && !creating {
		return errors.New("project disappeared; rediscover")
	}
	keepCreated := false
	if community {
		cleanup, err := stageCommunity(appsDir, t, q.Templates)
		if err != nil {
			return err
		}
		defer func() {
			if !keepCreated {
				cleanup()
			}
		}()
	}
	// Exclusive directory lock is bounded to this invocation; stale files are
	// never treated as authorization. O_EXCL deliberately fails after a crash.
	lock := filepath.Join(t.Directory, ".enb-node-compose.lock")
	lf, e := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return errors.New("project busy; inspect stale lock after interrupted helper")
	}
	lf.Close()
	defer os.Remove(lock)
	createdPath := ""
	defer func() {
		if createdPath != "" && !keepCreated {
			_ = os.Remove(createdPath)
		}
	}()
	if creating {
		if len(t.Files) != 1 || t.Files[0] != filepath.Join(t.Directory, "compose.yaml") || len(t.EnvFiles) != 0 || len(q.Files) != 1 || q.Files[0].Path != t.Files[0] || len(q.Files[0].Content) > 256<<10 {
			return errors.New("new project requires one compose.yaml and no external env files")
		}
		f, e := os.OpenFile(t.Files[0], os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return errors.New("source already exists or directory not writable")
		}
		createdPath = t.Files[0]
		_, e = f.WriteString(q.Files[0].Content)
		if e == nil {
			e = f.Sync()
		}
		f.Close()
		if e != nil {
			return e
		}
		q.Action = "apply"
	}
	files := []File{}
	env := []File{}
	total := 0
	for _, p := range t.Files {
		f, e := readFile(p)
		if e != nil {
			return e
		}
		files = append(files, f)
		total += len(f.Content)
	}
	paths := append([]string{}, t.EnvFiles...)
	if len(paths) == 0 {
		if _, e := os.Lstat(filepath.Join(t.Directory, ".env")); e == nil {
			paths = append(paths, filepath.Join(t.Directory, ".env"))
		}
	}
	for _, p := range paths {
		f, e := readFile(p)
		if e != nil {
			return e
		}
		env = append(env, f)
		total += len(f.Content)
	}
	if total > 256<<10 {
		return errors.New("sources too large")
	}
	base, clean, e := composeArgs(t, nil)
	if e != nil {
		return e
	}
	defer clean()
	resolved, e := command(ctx, "docker", append(base, "config", "--format", "json")...)
	if e != nil {
		return e
	}
	var doc map[string]any
	if json.Unmarshal(resolved, &doc) != nil {
		return errors.New("invalid Compose configuration")
	}
	if e = protectedCompose(doc, rows); e != nil {
		return e
	}
	versionData, _ := json.Marshal([]any{files, env, string(resolved)})
	sum := sha256.Sum256(versionData)
	version := hex.EncodeToString(sum[:])
	result := map[string]any{"files": files, "digest": version, "warnings": []string{}}
	if q.Action == "read" {
		// Logical Compose network keys differ from Docker's prefixed network
		// names. Return only safe form fields, never resolved environment/secrets.
		forms := map[string]any{}
		if services, ok := doc["services"].(map[string]any); ok {
			for name, value := range services {
				if service, ok := value.(map[string]any); ok {
					fields := map[string]any{}
					for _, key := range []string{"image", "command", "ports", "networks"} {
						fields[key] = service[key]
					}
					forms[name] = fields
				}
			}
		}
		result["service_fields"] = forms
		return json.NewEncoder(out).Encode(result)
	}
	if q.Action == "backup-read" {
		if len(q.Backup) != 32 || strings.Trim(q.Backup, "0123456789abcdef") != "" {
			return errors.New("invalid backup")
		}
		f, e := readFile(filepath.Join(t.Directory, ".enb-service-backups", q.Backup+".json"))
		if e != nil {
			return e
		}
		var b struct {
			Target string `json:"target"`
			Files  []File `json:"files"`
		}
		if json.Unmarshal([]byte(f.Content), &b) != nil || b.Target != t.ID {
			return errors.New("wrong backup target")
		}
		result["files"] = b.Files
		return json.NewEncoder(out).Encode(result)
	}
	if !creating && q.Digest != version {
		return errors.New("source changed; reload")
	}
	candidates := q.Files
	if len(candidates) == 0 {
		candidates = files
	}
	if len(candidates) != len(files) {
		return errors.New("candidate file list changed")
	}
	for i, f := range candidates {
		if f.Path != files[i].Path {
			return errors.New("candidate path changed")
		}
	}
	args, cleanup, e := composeArgs(t, candidates)
	if e != nil {
		return e
	}
	defer cleanup()
	candidate, e := command(ctx, "docker", append(args, "config", "--format", "json")...)
	if e != nil {
		return e
	}
	doc = nil
	if json.Unmarshal(candidate, &doc) != nil {
		return errors.New("invalid candidate")
	}
	if e = protectedCompose(doc, rows); e != nil {
		return e
	}
	result["files"] = candidates
	result["warnings"] = []string{"Containers may be recreated; backups restore configuration only, not database or volume data."}
	if q.Action == "validate" {
		return json.NewEncoder(out).Encode(result)
	}
	if q.Action == "logs" {
		b, e := command(ctx, "docker", append(base, "logs", "--no-color", "--tail", "100")...)
		if e != nil {
			return e
		}
		result["files"] = []File{}
		result["warnings"] = []string{string(b)}
		return json.NewEncoder(out).Encode(result)
	}
	if q.Action != "apply" && q.Action != "start" && q.Action != "stop" && q.Action != "restart" {
		return errors.New("unsupported Compose action")
	}
	// Save every affected container independently: a Compose application may
	// recreate the entire project. Each name has its own retention count.
	versions := []*savedVersion{}
	for _, c := range rows {
		if c.Project != t.Name {
			continue
		}
		saved, err := manager.saveVersion(ctx, c, "compose-"+q.Action, q.Policy, files, env)
		if err != nil {
			return err
		}
		if saved != nil {
			versions = append(versions, saved)
		}
	}
	if len(versions) > 0 {
		result["backup_id"] = versions[0].ID
	}
	if q.Action == "apply" {
		if _, e = command(ctx, "docker", append(args, "pull")...); e != nil {
			return e
		}
		for _, f := range append(append([]File{}, files...), env...) {
			now, e := readFile(f.Path)
			if e != nil || now.Content != f.Content {
				return errors.New("source changed during preflight")
			}
		}
		if community {
			for name, content := range q.Templates {
				now, err := readFile(filepath.Join(t.Directory, name))
				if err != nil || now.Content != content {
					return errors.New("template changed during preflight")
				}
			}
		}
		// Once a container may be created, retain its configuration even after
		// failure; do not strand a partially-created application without sources.
		keepCreated = true
		for _, f := range candidates {
			if e = atomicFile(f); e != nil {
				break
			}
		}
		if e == nil {
			_, e = command(ctx, "docker", append(base, "up", "-d", "--no-build", "--wait", "--wait-timeout", "60")...)
		}
		if e == nil {
			e = checkHealthURL(ctx, t.HealthURL)
		}
		if e != nil {
			restored := true
			for _, f := range files {
				if atomicFile(f) != nil {
					restored = false
				}
			}
			result["failed"] = true
			result["warnings"] = []string{"Apply failed; inspect running services and retained configuration backup. Configuration restored: " + map[bool]string{true: "yes", false: "no"}[restored]}
		}
	} else {
		args := append([]string{}, base...)
		if q.Action == "start" {
			args = append(args, "start", "--wait", "--wait-timeout", "60")
		} else {
			args = append(args, q.Action)
		}
		if _, e = command(ctx, "docker", args...); e != nil {
			return e
		}
		if q.Action == "restart" {
			deadline := time.Now().Add(60 * time.Second)
			for {
				state, e := command(ctx, "docker", append(base, "ps", "--all", "--format", "json")...)
				if e != nil {
					return e
				}
				var records []struct {
					State  string
					Health string
				}
				if json.Unmarshal(state, &records) != nil {
					for _, line := range bytes.Split(bytes.TrimSpace(state), []byte("\n")) {
						var r struct {
							State  string
							Health string
						}
						if json.Unmarshal(line, &r) != nil {
							return errors.New("invalid Compose status")
						}
						records = append(records, r)
					}
				}
				healthy := len(records) > 0
				for _, r := range records {
					if r.State != "running" || r.Health != "" && r.Health != "healthy" {
						healthy = false
					}
				}
				if healthy {
					break
				}
				if time.Now().After(deadline) {
					return errors.New("Compose did not become healthy after restart")
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Second):
				}
			}
		}
		if q.Action == "start" || q.Action == "restart" {
			if e = checkHealthURL(ctx, t.HealthURL); e != nil {
				return e
			}
		}
	}
	if result["failed"] != true {
		for _, saved := range versions {
			if err := manager.rotateVersions(ctx, saved, q.Policy); err != nil {
				result["retention_warning"] = "Operation succeeded, but version cleanup stopped; inspect retained versions on the host."
			}
		}
	}
	result["files"] = []File{}
	return json.NewEncoder(out).Encode(result)
}
