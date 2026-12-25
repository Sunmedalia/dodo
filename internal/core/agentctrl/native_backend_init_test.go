package agentctrl_test

import (
	nativebackend "dodo/internal/agentbackend/native"
	"dodo/internal/core/agentctrl"
)

func init() {
	agentctrl.SetTestDefaultAgentBackend(nativebackend.New())
}
