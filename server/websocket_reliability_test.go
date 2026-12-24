package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	v2 "github.com/NodokaQwQ/EasyNetworkBuilder-Node/protocol/v2"
	"github.com/NodokaQwQ/EasyNetworkBuilder-Node/runtimeconfig"
)

func TestAddV2AckEventIDDeduplicatesAndCaps(t *testing.T) {
	v2AckMu.Lock()
	old := v2AckEventIDs
	v2AckEventIDs = nil
	v2AckMu.Unlock()
	t.Cleanup(func() {
		v2AckMu.Lock()
		v2AckEventIDs = old
		v2AckMu.Unlock()
	})

	addV2AckEventID("dup-1")
	addV2AckEventID("dup-1")
	addV2AckEventID("dup-2")
	got := snapshotV2AckEventIDs()
	if len(got) != 2 || got[0] != "dup-1" || got[1] != "dup-2" {
		t.Fatalf("unexpected ack ids after dedup: %v", got)
	}

	for i := 0; i < v2SeenEventLimit+20; i++ {
		addV2AckEventID(fmt.Sprintf("cap-%d", i))
	}
	got = snapshotV2AckEventIDs()
	if len(got) != v2SeenEventLimit {
		t.Fatalf("ack ids length = %d, want capped at %d", len(got), v2SeenEventLimit)
	}
}

func TestNodemgtControlDispatchesAsynchronouslyInOrder(t *testing.T) {
	resetSeenEventsForTest(t)

	origHandle := nodemgtRuntimeHandle
	t.Cleanup(func() { nodemgtRuntimeHandle = origHandle })

	unblockFirst := make(chan struct{})
	firstStarted := make(chan struct{})
	var mu sync.Mutex
	var order []string
	allDone := make(chan struct{})

	nodemgtRuntimeHandle = func() func(any, string) bool {
		return func(params any, eventID string) bool {
			if eventID == "ev-ctrl-1" {
				close(firstStarted)
				<-unblockFirst
			}
			mu.Lock()
			order = append(order, eventID)
			done := len(order) == 2
			mu.Unlock()
			if done {
				close(allDone)
			}
			return true
		}
	}

	start := time.Now()
	ok1 := processV2Event(nil, v2.MethodNodemgtControl, map[string]any{"operation_id": "op-1", "kind": "coreCheck"}, "ev-ctrl-1")
	ok2 := processV2Event(nil, v2.MethodNodemgtControl, map[string]any{"operation_id": "op-2", "kind": "coreCheck"}, "ev-ctrl-2")
	elapsed := time.Since(start)
	if !ok1 || !ok2 {
		t.Fatalf("expected both nodemgt.control events to be accepted, got ok1=%v ok2=%v", ok1, ok2)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("processV2Event blocked caller for %v; nodemgt.control must run asynchronously", elapsed)
	}

	select {
	case <-firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("first nodemgt.control job never started")
	}
	close(unblockFirst)

	select {
	case <-allDone:
	case <-time.After(2 * time.Second):
		t.Fatal("queued nodemgt.control jobs did not finish")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(order) != 2 || order[0] != "ev-ctrl-1" || order[1] != "ev-ctrl-2" {
		t.Fatalf("expected FIFO execution order [ev-ctrl-1 ev-ctrl-2], got %v", order)
	}
}

func TestPostV2RPCRejectsJSONRPCErrorOnHTTP200(t *testing.T) {
	origEndpoint := flags.Endpoint
	origToken := flags.Token
	t.Cleanup(func() {
		flags.Endpoint = origEndpoint
		flags.Token = origToken
	})

	mode := "error"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		switch mode {
		case "error":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","error":{"code":-32000,"message":"boom"}}`))
		case "html":
			_, _ = w.Write([]byte(`<html><body>gateway error</body></html>`))
		default:
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","result":{"status":"success"}}`))
		}
	}))
	defer srv.Close()

	flags.Endpoint = srv.URL
	flags.Token = "test-token"

	req := v2.Request{JSONRPC: v2.Version, ID: "1", Method: v2.MethodNodemgtUsage, Params: map[string]any{"user_id": "u1", "bytes": 10}}
	if err := postV2RPC(req); err == nil {
		t.Fatal("expected postV2RPC to fail on HTTP 200 JSON-RPC error")
	}
	mode = "html"
	if err := postV2RPC(req); err == nil {
		t.Fatal("expected postV2RPC to fail on HTTP 200 HTML response")
	}
	mode = "ok"
	if err := postV2RPC(req); err != nil {
		t.Fatalf("expected postV2RPC to succeed on valid JSON-RPC response, got: %v", err)
	}
}

func TestProcessBasicInfoResponseRequestConfigStateOmitsNonColumnFields(t *testing.T) {
	origEndpoint := flags.Endpoint
	origToken := flags.Token
	t.Cleanup(func() {
		flags.Endpoint = origEndpoint
		flags.Token = origToken
	})

	runtimeconfig.Initialize(runtimeconfig.State{
		MonthRotate:         15,
		MonthRotateTime:     "00:00:00",
		MonthRotateTimezone: "Asia/Shanghai",
		Interval:            1,
	})

	var received struct {
		Params struct {
			Info        map[string]any   `json:"info"`
			ConfigState *v2.ConfigParams `json:"config_state"`
		} `json:"params"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","result":{"status":"success"}}`))
	}))
	defer srv.Close()

	flags.Endpoint = srv.URL
	flags.Token = "test-token"

	body := []byte(`{"jsonrpc":"2.0","id":"1","result":{"request_config_state":true}}`)
	if err := processBasicInfoResponse(body); err != nil {
		t.Fatalf("processBasicInfoResponse failed: %v", err)
	}
	if _, has := received.Params.Info["month_rotate_time"]; has {
		t.Fatalf("info must not include non-column month_rotate_time: %+v", received.Params.Info)
	}
	if _, has := received.Params.Info["month_rotate_timezone"]; has {
		t.Fatalf("info must not include non-column month_rotate_timezone: %+v", received.Params.Info)
	}
	if received.Params.ConfigState == nil || received.Params.ConfigState.MonthRotateTime == nil || *received.Params.ConfigState.MonthRotateTime != "00:00:00" {
		t.Fatalf("expected config_state to carry month_rotate_time, got %+v", received.Params.ConfigState)
	}
}
