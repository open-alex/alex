package domain

import (
	"context"
	"time"
)

// ExternalAgent contains public card metadata only. No credentials or headers.
type ExternalAgent struct {
	ID, Name, Endpoint, Version string
	Skills                      []string
	Enabled, Retired            bool
}

// AgentReceipt is a local delivery receipt, never proof of goal completion.
type AgentReceipt struct {
	ID, AgentID, State, Result, RemoteID string
	Recorded                             time.Time
}

// AgentDirectoryRepo scopes immutable endpoints and one-use requests to their owner.
type AgentDirectoryRepo interface {
	ExternalAgents(context.Context, AuthScope, string) ([]ExternalAgent, []AgentReceipt, error)
	GetExternalAgent(context.Context, AuthScope, string, string) (ExternalAgent, error)
	SaveExternalAgent(context.Context, AuthScope, string, ExternalAgent) error
	QueueDelegation(context.Context, AuthScope, string, string, string, string, time.Time) (bool, error)
	ClaimDelegation(context.Context, AuthScope, string, string, time.Time) (ExternalAgent, string, error)
	AgentTask(context.Context, AuthScope, string, string, string) (string, error)
	RecordDelegation(context.Context, AuthScope, string, string, string, string, string, string, time.Time) error
}
