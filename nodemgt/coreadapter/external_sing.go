package coreadapter

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/sagernet/sing-box/daemon"
	xstats "github.com/xtls/xray-core/app/stats/command"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/emptypb"
)

// Observer owns its own lock so shutdown can join it without the core lock.
// Cumulative totals deduplicate reconnect/reset snapshots.
type singObserver struct {
	mu          sync.Mutex
	cancel      context.CancelFunc
	done        chan struct{}
	totals      map[string]int64
	users       map[string]string
	live        map[string]Presence
	pending     map[string]int64
	err         string
	ready       chan struct{}
	closed      map[string]bool
	closedOrder []string
}

func newSingObserver(conn *grpc.ClientConn, secret string) *singObserver {
	ctx, cancel := context.WithCancel(metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+secret))
	o := &singObserver{cancel: cancel, done: make(chan struct{}), ready: make(chan struct{}), totals: map[string]int64{}, users: map[string]string{}, live: map[string]Presence{}, pending: map[string]int64{}}
	go func() {
		defer close(o.done)
		var ready sync.Once
		for ctx.Err() == nil {
			stream, err := daemon.NewStartedServiceClient(conn).SubscribeConnections(ctx, &daemon.SubscribeConnectionsRequest{Interval: int64(time.Second)})
			if err == nil {
				for {
					batch, e := stream.Recv()
					if e != nil {
						break
					}
					o.apply(batch)
					ready.Do(func() { close(o.ready) })
				}
			}
			if ctx.Err() != nil {
				return
			}
			o.mu.Lock()
			o.err = "native connection statistics disconnected; accounting may be incomplete"
			o.live = map[string]Presence{}
			o.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}()
	return o
}

func (o *singObserver) apply(batch *daemon.ConnectionEvents) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.err = ""
	if batch.Reset_ {
		o.live = map[string]Presence{}
		// Initial snapshots contain all active and recent closed connections.
		present := map[string]bool{}
		for _, ev := range batch.Events {
			present[ev.Id] = true
		}
		for id := range o.totals {
			if !present[id] {
				delete(o.totals, id)
				delete(o.users, id)
			}
		}
		o.closed = map[string]bool{}
		o.closedOrder = nil
	}
	for _, ev := range batch.Events {
		id := ev.Id
		if c := ev.Connection; c != nil {
			if c.User == "" {
				continue
			}
			if _, ok := o.totals[id]; !ok && len(o.totals) >= 200000 {
				o.err = "connection accounting cache full; restart core in a maintenance window"
				continue
			}
			o.users[id] = c.User
			total := c.UplinkTotal + c.DownlinkTotal
			if total > o.totals[id] {
				o.pending[c.User] += total - o.totals[id]
			}
			o.totals[id] = total
			if c.ClosedAt == 0 {
				p := Presence{UserID: c.User, Online: true}
				host, _, err := net.SplitHostPort(c.Source)
				if err == nil {
					p.IPs = []PresenceIP{{IP: host, SeenAt: time.Now().UTC()}}
				}
				o.live[id] = p
			}
		} else if u := o.users[id]; u != "" {
			delta := ev.UplinkDelta + ev.DownlinkDelta
			if delta > 0 {
				o.pending[u] += delta
				o.totals[id] += delta
			}
		}
		if ev.Type == daemon.ConnectionEventType_CONNECTION_EVENT_CLOSED || ev.Connection != nil && ev.Connection.ClosedAt != 0 {
			delete(o.live, id)
			if o.closed == nil {
				o.closed = map[string]bool{}
			}
			if !o.closed[id] {
				o.closed[id] = true
				o.closedOrder = append(o.closedOrder, id)
			}
			// Upstream retains 1000 closed connections; retain a larger bounded
			// tombstone window rather than leaking one entry per lifetime session.
			if len(o.closedOrder) > 4096 {
				drop := o.closedOrder[0]
				o.closedOrder = o.closedOrder[1:]
				delete(o.closed, drop)
				delete(o.totals, drop)
				delete(o.users, drop)
			}
		}
	}
}

func (e *External) connectAPI() error {
	if e.name == "xray" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := xstats.NewStatsServiceClient(e.conn).QueryStats(ctx, &xstats.QueryStatsRequest{Pattern: "user>>>"})
		if err != nil {
			return fmt.Errorf("Xray statistics API startup check failed")
		}
		return nil
	}
	if e.name != "sing-box" || e.secret == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+e.secret), 5*time.Second)
	defer cancel()
	_, err := daemon.NewStartedServiceClient(e.conn).GetVersion(ctx, &emptypb.Empty{})
	if err != nil {
		return fmt.Errorf("sing-box native API startup check failed")
	}
	e.observer = newSingObserver(e.conn, e.secret)
	select {
	case <-e.observer.ready:
		return nil
	case <-time.After(5 * time.Second):
		return fmt.Errorf("sing-box connection subscription startup check failed")
	}
}
