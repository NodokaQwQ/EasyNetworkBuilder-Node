package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NodokaQwQ/EasyNetworkBuilder-Node/nodemgt/coreadapter"
	"github.com/NodokaQwQ/EasyNetworkBuilder-Node/nodemgt/coremanager"
	v2 "github.com/NodokaQwQ/EasyNetworkBuilder-Node/protocol/v2"
	"github.com/blang/semver"
)

type coreSelection struct {
	Core           string    `json:"core"`
	Mode           string    `json:"mode"`
	Version        string    `json:"version"`
	AutoUpgrade    bool      `json:"auto_upgrade"`
	LastOperation  string    `json:"last_operation,omitempty"`
	Latest         string    `json:"latest_version,omitempty"`
	CheckedAt      time.Time `json:"checked_at,omitempty"`
	Error          string    `json:"error,omitempty"`
	CheckError     string    `json:"check_error,omitempty"`
	OperationError string    `json:"operation_error,omitempty"`
}

func (r *Runtime) initCores() error {
	r.coreSelections = map[string]coreSelection{}
	if raw, err := os.ReadFile(filepath.Join(r.dir, "core-selections.json")); err == nil {
		if err = json.Unmarshal(raw, &r.coreSelections); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if r.coreSelections == nil {
		r.coreSelections = map[string]coreSelection{}
	}
	for i, c := range r.cores {
		name := c.Name()
		sel := r.coreSelections[name]
		if sel.Mode != "" && sel.Mode != "embedded" && sel.Mode != "upstream" {
			return fmt.Errorf("invalid persisted core mode")
		}
		if sel.Mode == "upstream" {
			if !coremanager.ValidVersion(sel.Version) {
				return fmt.Errorf("invalid persisted core version")
			}
			binary := filepath.Join(r.dir, "cores", name, sel.Version, name)
			// Missing binaries must not fall back to a potentially vulnerable embedded core.
			c = coreadapter.NewExternal(name, sel.Version, binary, filepath.Join(r.dir, "core-runtime", name))
		} else {
			sel.Core = name
			sel.Mode = "embedded"
			r.coreSelections[name] = sel
		}
		s, err := coreadapter.NewSwitchable(c, filepath.Join(r.dir, "core-usage-"+name+".json"))
		if err != nil {
			return err
		}
		r.cores[i] = s
	}
	return nil
}

func (r *Runtime) saveCoreSelections() error {
	raw, err := json.Marshal(r.coreSelections)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(r.dir, "core-selections.json"), raw)
}

func (r *Runtime) configureCore(raw json.RawMessage, operation string) error {
	var sel coreSelection
	if err := json.Unmarshal(raw, &sel); err != nil {
		return err
	}
	if _, err := coremanager.Repository(sel.Core); err != nil {
		return err
	}
	if sel.Mode != "embedded" && sel.Mode != "upstream" {
		return fmt.Errorf("invalid core mode")
	}
	old := r.coreSelections[sel.Core]
	if operation != "" && old.LastOperation == operation {
		if old.OperationError != "" {
			return fmt.Errorf("%s", old.OperationError)
		}
		return nil
	}
	if sel.Mode == "upstream" {
		if !coremanager.ValidVersion(sel.Version) {
			return fmt.Errorf("explicit official version required")
		}
		if !strings.HasPrefix(operation, "auto:") && old.Mode == "upstream" && old.Version != sel.Version {
			sel.AutoUpgrade = false
		}
	} else {
		sel.Version = ""
		sel.AutoUpgrade = false
	}
	sel.LastOperation = operation
	sel.Latest = old.Latest
	sel.CheckedAt = old.CheckedAt
	sel.CheckError = old.CheckError
	for _, c := range r.cores {
		if c.Name() != sel.Core {
			continue
		}
		s, ok := c.(*coreadapter.Switchable)
		if !ok {
			return fmt.Errorf("switchable backend unavailable")
		}
		// Policy-only changes do not restart the live proxy.
		if old.Mode == sel.Mode && old.Version == sel.Version && old.Error == "" && s.Healthy() {
			r.coreSelections[sel.Core] = sel
			if err := r.saveCoreSelections(); err != nil {
				r.coreSelections[sel.Core] = old
				return err
			}
			return nil
		}
		var next coreadapter.Core
		if sel.Mode == "upstream" {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
			install := r.installCore
			if install == nil {
				install = coremanager.Install
			}
			binary, err := install(ctx, filepath.Join(r.dir, "cores"), sel.Core, sel.Version)
			cancel()
			if err != nil {
				return err
			}
			next = coreadapter.NewExternal(sel.Core, sel.Version, binary, filepath.Join(r.dir, "core-runtime", sel.Core))
		} else if sel.Core == "xray" {
			next = coreadapter.NewXray()
		} else {
			next = coreadapter.NewSingBox()
		}
		// Runtime includes usage acknowledged since the last proxy snapshot;
		// restoring embedded quota must not reset to the older staged total.
		r.mu.Lock()
		currentUsers := append([]coreadapter.UserSpec(nil), r.users...)
		r.mu.Unlock()
		if currentUsers != nil {
			s.StageUsers(currentUsers)
		}
		err := s.Switch(next, func() error {
			r.coreSelections[sel.Core] = sel
			if err := r.saveCoreSelections(); err != nil {
				r.coreSelections[sel.Core] = old
				return err
			}
			return nil
		})
		if err != nil {
			current := r.coreSelections[sel.Core]
			current.Error = err.Error()
			if current.LastOperation == operation {
				current.OperationError = err.Error()
			}
			r.coreSelections[sel.Core] = current
			_ = r.saveCoreSelections()
		}
		notifyLiveInbounds(coresHaveLiveInbounds(r.cores))
		return err
	}
	return fmt.Errorf("core unavailable")
}

func (r *Runtime) reportCoresLocked() {
	if r.result == nil {
		return
	}
	rows := []map[string]any{}
	for _, c := range r.cores {
		s, ok := c.(*coreadapter.Switchable)
		if !ok {
			continue
		}
		mode, w, err := s.BackendStatus()
		sel := r.coreSelections[c.Name()]
		if sel.Error != "" {
			err = sel.Error
		}
		rows = append(rows, map[string]any{"core": c.Name(), "mode": mode, "version": c.Version(), "desired_mode": sel.Mode, "desired_version": sel.Version, "auto_upgrade": sel.AutoUpgrade, "latest_version": sel.Latest, "checked_at": sel.CheckedAt, "running": c.LiveInbounds(), "warnings": w, "error": err, "check_error": sel.CheckError})
	}
	r.result(v2.MethodNodemgtControlResult, map[string]any{"core_status": rows, "status": "applied"})
}

func (r *Runtime) checkCoreUpdates() {
	if !r.coreUpdatesEnabled.Load() {
		return
	}
	if !r.coreUpdateBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer r.coreUpdateBusy.Store(false)
		for _, name := range []string{"xray", "sing-box"} {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			latest, err := coremanager.Latest(ctx, name)
			cancel()
			r.opMu.Lock()
			sel := r.coreSelections[name]
			sel.CheckedAt = time.Now().UTC()
			if err != nil {
				sel.CheckError = "official latest-version check failed"
			} else {
				sel.Latest = latest.Tag
				sel.CheckError = ""
			}
			r.coreSelections[name] = sel
			_ = r.saveCoreSelections()
			if err == nil && sel.Mode == "upstream" && sel.AutoUpgrade {
				v, e1 := semver.ParseTolerant(strings.TrimPrefix(sel.Version, "v"))
				n, e2 := semver.ParseTolerant(strings.TrimPrefix(latest.Tag, "v"))
				if e1 == nil && e2 == nil && (n.GT(v) || n.EQ(v) && sel.Error != "") {
					sel.Version = latest.Tag
					raw, _ := json.Marshal(sel)
					if er := r.configureCore(raw, fmt.Sprintf("auto:%s:%d", latest.Tag, time.Now().UnixNano())); er != nil {
						sel = r.coreSelections[name]
						sel.Error = er.Error()
						r.coreSelections[name] = sel
						_ = r.saveCoreSelections()
					}
				}
			}
			r.reportCoresLocked()
			r.opMu.Unlock()
		}
	}()
}

// EnableCoreUpdates is called by the connected server, not by offline Runtime
// constructors. It also makes background-network ownership explicit in tests.
func (r *Runtime) EnableCoreUpdates() { r.coreUpdatesEnabled.Store(true); r.checkCoreUpdates() }
