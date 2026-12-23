package server

import (
	"log"

	nodemgtruntime "github.com/NodokaQwQ/EasyNetworkBuilder-Node/nodemgt/runtime"
	v2 "github.com/NodokaQwQ/EasyNetworkBuilder-Node/protocol/v2"
)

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

func nodemgtRuntimeHandle() func(any, string) bool {
	rt := nodemgtruntime.Current()
	if rt == nil {
		return nil
	}
	return rt.HandleControl
}
