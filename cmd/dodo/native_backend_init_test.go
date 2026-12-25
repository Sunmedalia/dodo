package main

import (
	nativebackend "dodo/internal/agentbackend/native"
	"dodo/internal/core"
)

func init() {
	core.SetTestDefaultAgentBackend(nativebackend.New())
}
