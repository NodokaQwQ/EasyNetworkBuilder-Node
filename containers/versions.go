package containers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Versions contain private configuration and a pinned image, not writable layers
// or volume/database data. Never return Inspect or Env to the console or logs.
type containerVersion struct {
	Name        string          `json:"name"`
	ContainerID string          `json:"container_id"`
	Operation   string          `json:"operation"`
	CreatedAt   time.Time       `json:"created_at"`
	Image       string          `json:"image"`
	ImageTag    string          `json:"image_tag"`
	Inspect     json.RawMessage `json:"inspect"`
	Files       []File          `json:"files,omitempty"`
	Env         []File          `json:"env,omitempty"`
}

type savedVersion struct {
	ID, Directory string
	Version       containerVersion
}

func validateRetention(p Policy) error {
	if len(p.ContainerRetention) > 2000 {
		return errors.New("too many version policies")
	}
	for key, n := range p.ContainerRetention {
		if !strings.HasPrefix(key, "name:") || len(key) > 260 || n < 0 || n > 100 {
			return errors.New("version retention must be 0–100")
		}
	}
	return nil
}

func retentionFor(p Policy, name string) int {
	if n, ok := p.ContainerRetention["name:"+name]; ok {
		return n
	}
	return 1
}

func privateDirectory(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	for part := path; part != "/" && part != "."; part = filepath.Dir(part) {
		s, err := os.Lstat(part)
		if err != nil || !s.IsDir() || s.Mode()&os.ModeSymlink != 0 {
			return errors.New("unsafe version directory")
		}
	}
	s, err := os.Stat(path)
	if err != nil || s.Mode().Perm() != 0700 {
		return errors.New("version directory must be private (0700)")
	}
	return nil
}

func (m *Manager) versionRoot() string {
	if m.VersionDirectory != "" {
		return m.VersionDirectory
	}
	return "/app/nodemgt/container-versions"
}

func versionKey(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}

func (m *Manager) saveVersion(ctx context.Context, c Container, operation string, p Policy, files, env []File) (*savedVersion, error) {
	if err := validateRetention(p); err != nil {
		return nil, err
	}
	if retentionFor(p, c.Name) == 0 {
		return nil, nil
	}
	dir := filepath.Join(m.versionRoot(), versionKey(c.Name))
	if err := privateDirectory(m.versionRoot()); err != nil {
		return nil, err
	}
	if err := privateDirectory(dir); err != nil {
		return nil, err
	}
	b, err := m.api(ctx, "GET", "/containers/"+c.ID+"/json", nil)
	if err != nil {
		return nil, err
	}
	var inspect struct {
		ID          string `json:"Id"`
		Name, Image string
	}
	if json.Unmarshal(b, &inspect) != nil || inspect.ID != c.ID || strings.TrimPrefix(inspect.Name, "/") != c.Name || !strings.HasPrefix(inspect.Image, "sha256:") || !identity.MatchString(inspect.Image) {
		return nil, errors.New("cannot capture original container image/configuration; no changes made")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	id := strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + hex.EncodeToString(nonce[:])
	repo := "enb-version-" + versionKey(c.Name)
	tag := repo + ":" + id
	if _, err := m.api(ctx, "POST", "/images/"+url.PathEscape(inspect.Image)+"/tag?repo="+repo+"&tag="+id, nil); err != nil {
		return nil, err
	}
	v := containerVersion{Name: c.Name, ContainerID: c.ID, Operation: operation, CreatedAt: time.Now().UTC(), Image: inspect.Image, ImageTag: tag, Inspect: b, Files: files, Env: env}
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(data) > 2<<20 {
		return nil, errors.New("version record too large; no changes made")
	}
	f, err := os.OpenFile(filepath.Join(dir, id+".json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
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
		err = syncDirectory(dir)
	}
	if err != nil {
		return nil, err
	}
	return &savedVersion{ID: id, Directory: dir, Version: v}, nil
}

// Rotate only after a successful operation. Failures retain their pre-operation
// version even if this temporarily exceeds the configured limit. Setting zero
// does not delete historical versions. Never touch unrelated/legacy backups.
func (m *Manager) rotateVersions(ctx context.Context, saved *savedVersion, p Policy) error {
	if saved == nil {
		return nil
	}
	entries, err := os.ReadDir(saved.Directory)
	if err != nil {
		return err
	}
	versions := []string{}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			versions = append(versions, entry.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(versions)))
	keep := retentionFor(p, saved.Version.Name)
	for i, name := range versions {
		if i < keep {
			continue
		}
		path := filepath.Join(saved.Directory, name)
		data, err := readVersion(path)
		if err != nil {
			return err
		}
		var old containerVersion
		if json.Unmarshal(data, &old) != nil || old.Name != saved.Version.Name || !identity.MatchString(old.ContainerID) || strings.Contains(old.ContainerID, "/") || old.ImageTag != "enb-version-"+versionKey(old.Name)+":"+strings.TrimSuffix(name, ".json") {
			return errors.New("invalid version record; cleanup stopped")
		}
		if old.Operation == "configure" {
			for _, id := range append(append([]string{}, p.ProtectedIDs...), p.ForcedIDs...) {
				if id == old.ContainerID {
					return errors.New("retained container is protected; cleanup stopped")
				}
			}
			for _, name := range p.ProtectedNames {
				if name == old.Name {
					return errors.New("container versions are protected; cleanup stopped")
				}
			}
			// A configured old container is removable only if still stopped,
			// detached and carrying our exact previous-container name and ID.
			b, err := m.api(ctx, "GET", "/containers/"+old.ContainerID+"/json", nil)
			if err != nil {
				return errors.New("retained container unavailable; inspect versions before cleanup")
			}
			var d struct {
				ID              string `json:"Id"`
				Name            string
				State           struct{ Running, Paused bool }
				NetworkSettings struct{ Networks map[string]any }
			}
			if json.Unmarshal(b, &d) != nil || d.ID != old.ContainerID || !strings.HasPrefix(strings.TrimPrefix(d.Name, "/"), old.Name+"-previous-") || d.State.Running || d.State.Paused || len(d.NetworkSettings.Networks) > 0 {
				return errors.New("retained container changed; cleanup stopped")
			}
			if _, err = m.api(ctx, "DELETE", "/containers/"+old.ContainerID+"?force=false&v=false", nil); err != nil {
				return err
			}
		}
		if _, err := m.api(ctx, "DELETE", "/images/"+url.PathEscape(old.ImageTag)+"?force=false&noprune=true", nil); err != nil {
			return err
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return syncDirectory(saved.Directory)
}

func (m *Manager) versionedContainerAction(ctx context.Context, c Container, action string, p Policy) (json.RawMessage, error) {
	saved, err := m.saveVersion(ctx, c, action, p, nil, nil)
	if err != nil {
		return nil, err
	}
	method, path := "POST", "/containers/"+c.ID+"/"+action+"?t=20"
	if action == "remove" {
		method, path = "DELETE", "/containers/"+c.ID+"?force=false&v=false"
	}
	if _, err := m.api(ctx, method, path, nil); err != nil {
		return nil, err
	}
	result := map[string]any{}
	if saved != nil {
		result["backup_id"] = saved.ID
	}
	if err := m.rotateVersions(ctx, saved, p); err != nil {
		result["retention_warning"] = "Operation succeeded but version cleanup stopped; inspect retained versions on the host."
	}
	return encode(result)
}

func readVersion(path string) ([]byte, error) {
	if err := regular(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, (2<<20)+1))
	if err != nil || len(b) > 2<<20 {
		return nil, errors.New("invalid version size")
	}
	return b, nil
}
