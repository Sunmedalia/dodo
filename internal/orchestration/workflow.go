package orchestration

import (
	orchproto "dodo/internal/orchestration/proto"
)

type (
	Workflow = orchproto.Workflow
	Role     = orchproto.Role
	Step     = orchproto.Step
)

func ParseWorkflow(b []byte) (*Workflow, error) { return orchproto.ParseWorkflow(b) }
