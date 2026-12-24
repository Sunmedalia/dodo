// Package orchestration tracks durable tasks independently of terminal lifetimes.
package orchestration

import (
	orchproto "dodo/internal/orchestration/proto"
)

const Action = orchproto.Action

func ID(prefix string) string           { return orchproto.ID(prefix) }
func Terminal(s string) bool            { return orchproto.Terminal(s) }
func SupportsWorkerAgent(s string) bool { return orchproto.SupportsWorkerAgent(s) }

type (
	Request            = orchproto.Request
	Run                = orchproto.Run
	Task               = orchproto.Task
	Dispatch           = orchproto.Dispatch
	Location           = orchproto.Location
	VerificationRecord = orchproto.VerificationRecord
	Result             = orchproto.Result
	Gate               = orchproto.Gate
	Event              = orchproto.Event
	Response           = orchproto.Response
)
