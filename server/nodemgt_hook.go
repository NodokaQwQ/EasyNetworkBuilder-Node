package server

import (
	"log"
	"sync"

	nodemgtruntime "github.com/NodokaQwQ/EasyNetworkBuilder-Node/nodemgt/runtime"
	v2 "github.com/NodokaQwQ/EasyNetworkBuilder-Node/protocol/v2"
)

type nodemgtControlJob struct {
	handler func(any, string) bool
	params  any
	eventID string
}

var (
	nodemgtControlOnce sync.Once
	nodemgtControlCh   = make(chan nodemgtControlJob, 64)
)

func startNodemgtControlWorker() {
	nodemgtControlOnce.Do(func() {
		go func() {
			for job := range nodemgtControlCh {
				if job.handler != nil && !job.handler(job.params, job.eventID) {
					forgetV2Event(job.eventID)
				}
			}
		}()
	})
}

func enqueueNodemgtControl(handler func(any, string) bool, params any, eventID string) bool {
	if handler == nil {
		return false
	}
	startNodemgtControlWorker()
	select {
	case nodemgtControlCh <- nodemgtControlJob{
		handler: handler,
		params:  params,
		eventID: eventID,
	}:
		return true
	default:
		log.Printf("nodemgt.control queue full; dropping event %s for retry", eventID)
		return false
	}
}

func StartNodemgtRuntime(configFile string) {
	rt, err := nodemgtruntime.Start(configFile, func(method string, params any) {
		req := v2.Request{JSONRPC: v2.Version, ID: method, Method: method, Params: params}
		if err := postV2RPC(req); err != nil {
			log.Printf("nodemgt result %s: %v", method, err)
		}
	})
	if err != nil {
		log.Printf("nodemgt runtime: %v", err)
		return
	}
	rt.SetSender(func(method string, params any) error {
		req := v2.Request{JSONRPC: v2.Version, ID: method, Method: method, Params: params}
		if err := postV2RPC(req); err != nil {
			log.Printf("nodemgt result %s: %v", method, err)
			return err
		}
		return nil
	})
	rt.EnableCoreUpdates()
}

var nodemgtRuntimeHandle = func() func(any, string) bool {
	rt := nodemgtruntime.Current()
	if rt == nil {
		return nil
	}
	return rt.HandleControl
}
