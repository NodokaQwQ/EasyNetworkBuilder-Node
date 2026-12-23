package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	pkg_flags "github.com/NodokaQwQ/EasyNetworkBuilder-Node/cmd/flags"
	"github.com/NodokaQwQ/EasyNetworkBuilder-Node/containers"
	v2 "github.com/NodokaQwQ/EasyNetworkBuilder-Node/protocol/v2"
)

var containerCommands = struct {
	sync.Mutex
	active map[string]context.CancelFunc
}{active: map[string]context.CancelFunc{}}
var containerRequestID = regexp.MustCompile(`^[a-f0-9-]{36}$`)

func processContainersEvent(method string, params any) bool {
	var q v2.ContainersRequest
	if v2.BindParams(params, &q) != nil || !containerRequestID.MatchString(q.RequestID) {
		return true
	}
	containerCommands.Lock()
	if method == v2.MethodAgentContainersCancel {
		if cancel := containerCommands.active[q.RequestID]; cancel != nil {
			cancel()
		}
		containerCommands.Unlock()
		return true
	}
	if _, exists := containerCommands.active[q.RequestID]; exists {
		containerCommands.Unlock()
		return true
	}
	if len(containerCommands.active) > 0 {
		containerCommands.Unlock()
		go reportContainers(v2.ContainersResult{RequestID: q.RequestID, Error: "another host container operation is running"})
		return true
	}
	ctx, cancel := context.WithDeadline(context.Background(), q.Deadline)
	containerCommands.active[q.RequestID] = cancel
	containerCommands.Unlock()
	go func() {
		defer cancel()
		defer func() {
			containerCommands.Lock()
			delete(containerCommands.active, q.RequestID)
			containerCommands.Unlock()
		}()
		result := v2.ContainersResult{RequestID: q.RequestID}
		if !pkg_flags.PermissionAllowed("containers") {
			result.Error = "host container management permission is disabled"
			reportContainers(result)
			return
		}
		if q.Deadline.IsZero() || time.Until(q.Deadline) > 4*time.Minute || ctx.Err() != nil {
			result.Error = "container request expired"
			reportContainers(result)
			return
		}
		// Durable acceptance before execution: replay after a process restart must
		// never repeat a potentially non-idempotent Docker/Compose mutation.
		dir := "/app/nodemgt/container-requests"
		readonly := q.Action == "inventory" || q.Action == "resources" || q.Action == "container-stats" || q.Action == "container-logs" || q.Action == "container-compose-read" || q.Action == "container-compose-validate" || q.Action == "compose" && composeReadOnly(q.Payload)
		if !readonly {
			if os.MkdirAll(dir, 0700) != nil {
				result.Error = "cannot persist operation acceptance"
				reportContainers(result)
				return
			}
			marker := filepath.Join(dir, q.RequestID)
			f, e := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if e != nil {
				result.Error = "operation already accepted; inspect host state, do not replay"
				reportContainers(result)
				return
			}
			_, e = f.WriteString(q.Action)
			if e == nil {
				e = f.Sync()
			}
			closeErr := f.Close()
			if e == nil {
				e = closeErr
			}
			if e == nil {
				directory, openErr := os.Open(dir)
				if openErr != nil {
					e = openErr
				} else {
					e = directory.Sync()
					_ = directory.Close()
				}
			}
			if e != nil {
				result.Error = "cannot persist operation acceptance"
				reportContainers(result)
				return
			}
		}
		var e error
		manager := containers.New()
		manager.SelfToken = flags.Token
		result.Data, e = manager.Execute(ctx, q.Action, q.Payload)
		if e != nil {
			result.Error = e.Error()
		}
		reportContainers(result)
	}()
	return true
}

func composeReadOnly(payload []byte) bool {
	var q struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(payload, &q) != nil {
		return false
	}
	return q.Action == "read" || q.Action == "validate" || q.Action == "logs" || q.Action == "backup-read"
}

func reportContainers(result v2.ContainersResult) {
	// No credentials/source previews are written to local operation journals.
	if len(result.Data) > 1<<20 {
		result.Data = nil
		result.Error = "container result exceeds limit"
	}
	_ = postV2RPC(v2.Request{JSONRPC: v2.Version, Method: v2.MethodAgentContainersResult, Params: result})
}
