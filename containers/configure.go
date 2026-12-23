package containers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Only selected configuration fields are editable. The original inspect stays
// inside Node: environment variables and credentials are never round-tripped.
type PortBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}
type BasicConfig struct {
	Command  []string                 `json:"command"`
	Ports    map[string][]PortBinding `json:"ports"`
	Networks []string                 `json:"networks"`
}

func validateBasicConfig(c BasicConfig) error {
	if len(c.Command) > 64 || len(c.Ports) > 100 || len(c.Networks) == 0 || len(c.Networks) > 16 {
		return errors.New("invalid configuration size")
	}
	for _, arg := range c.Command {
		if len(arg) > 4096 || strings.ContainsRune(arg, 0) {
			return errors.New("invalid command argument")
		}
	}
	for port, bindings := range c.Ports {
		parts := strings.Split(port, "/")
		if len(parts) != 2 || (parts[1] != "tcp" && parts[1] != "udp" && parts[1] != "sctp") || !validPort(parts[0]) || len(bindings) > 16 {
			return errors.New("invalid port mapping")
		}
		for _, b := range bindings {
			if !validPort(b.HostPort) || (b.HostIP != "" && net.ParseIP(b.HostIP) == nil) {
				return errors.New("invalid host port or IP")
			}
		}
	}
	seen := map[string]bool{}
	for _, n := range c.Networks {
		if !identity.MatchString(n) || strings.ContainsAny(n, "/:@+") || n == "host" || n == "none" || seen[n] {
			return errors.New("select distinct bridge networks")
		}
		seen[n] = true
	}
	return nil
}
func validPort(s string) bool {
	n, e := strconv.Atoi(s)
	return e == nil && n > 0 && n <= 65535 && strconv.Itoa(n) == s
}

func (m *Manager) configure(ctx context.Context, c Container, payload json.RawMessage) (json.RawMessage, error) {
	if c.Project != "" {
		return nil, errors.New("edit the original Compose source for this container")
	}
	var q struct {
		Config BasicConfig `json:"config"`
		Digest string      `json:"digest"`
		Policy Policy      `json:"policy"`
	}
	if json.Unmarshal(payload, &q) != nil {
		return nil, errors.New("invalid configuration")
	}
	if err := validateBasicConfig(q.Config); err != nil {
		return nil, err
	}
	rows, err := m.Inventory(ctx, q.Policy)
	if err != nil {
		return nil, err
	}
	for _, other := range rows {
		if other.ID == c.ID {
			if other.Protected != "" {
				return nil, errors.New("container protection changed")
			}
			c = other
		}
		if other.Protected != "" {
			for _, n := range q.Config.Networks {
				if _, ok := other.Networks[n]; ok {
					return nil, errors.New("cannot attach to a protected control network")
				}
			}
		}
	}
	for _, n := range q.Config.Networks {
		b, e := m.api(ctx, "GET", "/networks/"+url.PathEscape(n), nil)
		if e != nil {
			return nil, e
		}
		var network struct {
			Driver   string
			Internal bool
		}
		if json.Unmarshal(b, &network) != nil || network.Driver != "bridge" {
			return nil, errors.New("only existing bridge networks can be selected")
		}
	}
	b, err := m.api(ctx, "GET", "/containers/"+c.ID+"/json", nil)
	if err != nil {
		return nil, err
	}
	var original struct {
		ID         string `json:"Id"`
		Image      string
		Config     map[string]any
		HostConfig map[string]any
		State      struct {
			Running bool
			Paused  bool
		}
		Mounts []Mount
	}
	if json.Unmarshal(b, &original) != nil || original.Config == nil || original.HostConfig == nil || original.ID != c.ID {
		return nil, errors.New("invalid original configuration")
	}
	// Optimistic concurrency uses the same safe public fields shown by the UI.
	if q.Digest != c.ConfigDigest || q.Digest != inspectConfigurationDigest(b, c) {
		return nil, errors.New("container configuration changed; reopen details")
	}
	mode, _ := original.HostConfig["NetworkMode"].(string)
	if mode == "host" || mode == "none" || strings.HasPrefix(mode, "container:") || original.HostConfig["AutoRemove"] == true || original.State.Paused || original.HostConfig["Privileged"] == true || original.HostConfig["PidMode"] == "host" || original.HostConfig["IpcMode"] == "host" || original.HostConfig["ReadonlyRootfs"] == true {
		return nil, errors.New("advanced or paused container must be managed with Compose/CLI")
	}
	for _, key := range []string{"Links", "VolumesFrom", "Devices", "DeviceRequests", "CapAdd"} {
		if values, ok := original.HostConfig[key].([]any); ok && len(values) > 0 {
			return nil, errors.New("advanced host capabilities or container dependencies require Compose/CLI")
		}
	}
	for _, endpoint := range c.Networks {
		if old, ok := endpoint.(map[string]any); ok && old["IPAMConfig"] != nil {
			return nil, errors.New("static network addresses require Compose/CLI")
		}
	}
	// Keep existing named AND anonymous volumes by identity; never silently
	// replace an anonymous volume with a new empty one during recreation.
	mounts, _ := original.HostConfig["Mounts"].([]any)
	binds, _ := original.HostConfig["Binds"].([]any)
	for _, mount := range original.Mounts {
		if mount.Type != "volume" {
			continue
		}
		covered := false
		for _, v := range mounts {
			if v, ok := v.(map[string]any); ok && v["Target"] == mount.Destination {
				covered = true
			}
		}
		for _, v := range binds {
			if v, ok := v.(string); ok {
				parts := strings.Split(v, ":")
				if len(parts) > 1 && parts[1] == mount.Destination {
					covered = true
				}
			}
		}
		if !covered {
			if mount.Name == "" {
				return nil, errors.New("volume identity unavailable")
			}
			mounts = append(mounts, map[string]any{"Type": "volume", "Source": mount.Name, "Target": mount.Destination, "ReadOnly": !mount.RW})
		}
	}
	original.HostConfig["Mounts"] = mounts
	original.HostConfig["PortBindings"] = q.Config.Ports
	original.HostConfig["NetworkMode"] = q.Config.Networks[0]
	original.Config["Cmd"] = q.Config.Command
	exposed, _ := original.Config["ExposedPorts"].(map[string]any)
	if exposed == nil {
		exposed = map[string]any{}
	}
	for p := range q.Config.Ports {
		exposed[p] = map[string]any{}
	}
	original.Config["ExposedPorts"] = exposed
	// Pin the actual existing image ID, not a potentially moved tag.
	original.Config["Image"] = original.Image
	original.Config["HostConfig"] = original.HostConfig
	endpoints := map[string]any{}
	for _, n := range q.Config.Networks {
		ep := map[string]any{}
		if old, ok := c.Networks[n].(map[string]any); ok {
			for _, key := range []string{"Aliases", "IPAMConfig", "DriverOpts"} {
				if value, ok := old[key]; ok {
					ep[key] = value
				}
			}
		}
		endpoints[n] = ep
	}
	original.Config["NetworkingConfig"] = map[string]any{"EndpointsConfig": endpoints}
	saved, err := m.saveVersion(ctx, c, "configure", q.Policy, nil, nil)
	if err != nil {
		return nil, err
	}
	backupName := c.Name + "-previous-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	// A retained old container must not come back after a daemon restart and
	// compete with the replacement for ports or shared application data.
	originalRestart := original.HostConfig["RestartPolicy"]
	if _, err = m.api(ctx, "POST", "/containers/"+c.ID+"/update", map[string]any{"RestartPolicy": map[string]any{"Name": "no"}}); err != nil {
		return nil, err
	}
	if original.State.Running {
		if _, err = m.api(ctx, "POST", "/containers/"+c.ID+"/stop?t=20", nil); err != nil {
			recovery, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = m.api(recovery, "POST", "/containers/"+c.ID+"/update", map[string]any{"RestartPolicy": originalRestart})
			return nil, err
		}
	}
	disconnected := []string{}
	rollback := func(createdID string) {
		recovery, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		if createdID != "" {
			if _, e := m.api(recovery, "DELETE", "/containers/"+createdID+"?force=true&v=false", nil); e != nil {
				return
			}
		}
		if _, e := m.api(recovery, "POST", "/containers/"+c.ID+"/rename?name="+url.QueryEscape(c.Name), nil); e != nil {
			return
		}
		_, _ = m.api(recovery, "POST", "/containers/"+c.ID+"/update", map[string]any{"RestartPolicy": originalRestart})
		for _, n := range disconnected {
			ep := map[string]any{}
			if old, ok := c.Networks[n].(map[string]any); ok {
				for _, key := range []string{"Aliases", "IPAMConfig", "DriverOpts"} {
					if value, ok := old[key]; ok {
						ep[key] = value
					}
				}
			}
			if _, e := m.api(recovery, "POST", "/networks/"+url.PathEscape(n)+"/connect", map[string]any{"Container": c.ID, "EndpointConfig": ep}); e != nil {
				return
			}
		}
		if original.State.Running {
			_, _ = m.api(recovery, "POST", "/containers/"+c.ID+"/start", nil)
		}
	}
	if _, err = m.api(ctx, "POST", "/containers/"+c.ID+"/rename?name="+url.QueryEscape(backupName), nil); err != nil {
		rollback("")
		return nil, errors.New("rename failed; original recovery attempted, inspect host state")
	}
	// Disconnect retained endpoints so Docker aliases continue to resolve only
	// to the replacement. Recovery reconnects before restarting the original.
	for n := range c.Networks {
		if _, err = m.api(ctx, "POST", "/networks/"+url.PathEscape(n)+"/disconnect", map[string]any{"Container": c.ID, "Force": false}); err != nil {
			rollback("")
			return nil, errors.New("network detach failed; original retained, inspect network endpoints")
		}
		disconnected = append(disconnected, n)
	}
	b, err = m.api(ctx, "POST", "/containers/create?name="+url.QueryEscape(c.Name), original.Config)
	if err != nil {
		// Creation may have completed even when the response was lost. Never
		// force-delete an unknown container; leave the retained original intact.
		rollback("")
		return nil, errors.New("creation failed or delivery uncertain; original retained, inspect host before retrying")
	}
	var created struct {
		ID string `json:"Id"`
	}
	if json.Unmarshal(b, &created) != nil || !identity.MatchString(created.ID) {
		return nil, errors.New("invalid create result; original retained, inspect host")
	}
	if original.State.Running {
		if _, err = m.api(ctx, "POST", "/containers/"+created.ID+"/start", nil); err != nil {
			rollback(created.ID)
			return nil, errors.New("start failed; original recovery attempted, verify health manually")
		}
	}
	result := map[string]any{"id": created.ID}
	if saved != nil {
		result["backup_id"] = saved.ID
		if err := m.rotateVersions(ctx, saved, q.Policy); err != nil {
			result["retention_warning"] = "Container changed, but old version cleanup stopped; inspect retained versions on the host."
		}
	} else {
		// Even with saving disabled keep the original until replacement startup
		// succeeds, so immediate failure recovery is not needlessly weakened.
		if _, err := m.api(ctx, "DELETE", "/containers/"+c.ID+"?force=false&v=false", nil); err != nil {
			result["retention_warning"] = "Container changed, but temporary original cleanup failed; inspect the host."
		}
	}
	return encode(result)
}

func inspectConfigurationDigest(inspect []byte, c Container) string {
	var raw struct {
		Config     any
		HostConfig any
		Image      string
	}
	_ = json.Unmarshal(inspect, &raw)
	// Secret configuration participates only in a one-way local digest. State,
	// statistics and writable-layer size do not invalidate a configuration edit.
	b, _ := json.Marshal([]any{raw.Config, raw.HostConfig, raw.Image, c.ID, c.Ports, c.Networks, c.Mounts})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (m *Manager) containerCompose(ctx context.Context, c Container, action string, payload json.RawMessage) (json.RawMessage, error) {
	if c.Project == "" || c.ConfigFiles == "" || c.Directory == "" {
		return nil, errors.New("original Compose sources unavailable")
	}
	var q composeRequest
	if json.Unmarshal(payload, &q) != nil {
		return nil, errors.New("invalid Compose request")
	}
	q.Target = Target{ID: c.Project, Kind: "compose", Name: c.Project, Directory: c.Directory, Files: strings.Split(c.ConfigFiles, ",")}
	if c.EnvironmentFile != "" {
		q.Target.EnvFiles = strings.Split(c.EnvironmentFile, ",")
	}
	q.Action = strings.TrimPrefix(action, "compose-")
	b, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	return m.compose(ctx, b)
}
