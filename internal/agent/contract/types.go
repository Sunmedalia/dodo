package contract

import (
	"encoding/json"
	"time"
)

// ContentPart is a provider-agnostic message block shared across agent
// contracts, LLM providers, and workbench adapters.
type ContentPart struct {
	Type string `json:"type"` // "text" | "image" | "thinking" | "redacted_thinking" | "tool_use" | "tool_result"
	Text string `json:"text,omitempty"`
	// Signature is the Anthropic per-block thinking signature, or, on a
	// "tool_use" part, the Gemini thoughtSignature of that functionCall part.
	Signature string `json:"signature,omitempty"`
	// MimeType identifies the media type (e.g. "image/png") for "image" parts.
	MimeType string `json:"mimeType,omitempty"`
	// Data holds the opaque payload of an Anthropic "redacted_thinking" block,
	// or base64-encoded bytes for an "image" part.
	Data string `json:"data,omitempty"`
	// ItemID and EncryptedContent preserve OpenAI Responses API reasoning items
	// across stateless (store:false) multi-turn tool loops.
	ItemID           string          `json:"itemId,omitempty"`
	EncryptedContent string          `json:"encryptedContent,omitempty"`
	ToolCallID       string          `json:"toolCallId,omitempty"`
	ToolName         string          `json:"toolName,omitempty"`
	Input            json.RawMessage `json:"input,omitempty"`
	IsError          bool            `json:"isError,omitempty"`
	CachePoint       bool            `json:"cachePoint,omitempty"`
	// Images carries optional multimodal image attachments returned by a
	// "tool_result" part (e.g. Read on a workspace PNG/JPEG/WebP/GIF).
	Images []ContentPart `json:"images,omitempty"`
}

// FileDiff records a single file change produced by a tool call for UI & Review.
type FileDiff struct {
	Path      string
	OldText   string
	OldExists bool
	NewText   string
	Added     int
	Removed   int
}

// GoalCriterion represents one verifiable acceptance criterion tracked during /goal mode.
type GoalCriterion struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Status   string `json:"status"` // "pending" | "in_progress" | "verified" | "blocked"
	Evidence string `json:"evidence,omitempty"`
}

// GoalStatus represents the lifecycle state of an autonomous /goal run.
type GoalStatus string

const (
	GoalIdle      GoalStatus = ""
	GoalRunning   GoalStatus = "running"
	GoalPaused    GoalStatus = "paused"
	GoalCompleted GoalStatus = "completed"
	GoalBlocked   GoalStatus = "blocked"
	GoalFailed    GoalStatus = "failed"
	GoalCancelled GoalStatus = "cancelled"
)

// GoalConfig configures one autonomous /goal run.
type GoalConfig struct {
	Objective      string        `json:"objective"`
	VerifyCmd      string        `json:"verifyCmd,omitempty"`
	MaxIterations  int           `json:"maxIterations,omitempty"`
	MaxCostUSD     float64       `json:"maxCostUsd,omitempty"`
	Timeout        time.Duration `json:"timeout,omitempty"`
	VerifySubagent bool          `json:"verifySubagent,omitempty"`
}

// GoalState holds persisted progress for a session's active or recent Goal.
type GoalState struct {
	ID              string          `json:"id"`
	Config          GoalConfig      `json:"config"`
	Status          GoalStatus      `json:"status"`
	Iteration       int             `json:"iteration"`
	Criteria        []GoalCriterion `json:"criteria,omitempty"`
	Summary         string          `json:"summary,omitempty"`
	BlockerReason   string          `json:"blockerReason,omitempty"`
	BlockerQuestion string          `json:"blockerQuestion,omitempty"`
	LastVerifyOut   string          `json:"lastVerifyOut,omitempty"`
	StartedAt       time.Time       `json:"startedAt"`
	UpdatedAt       time.Time       `json:"updatedAt"`
	TotalCostNano   int64           `json:"totalCostNano,omitempty"`
	NoProgressCount int             `json:"noProgressCount,omitempty"`
	AuditRejections int             `json:"auditRejections,omitempty"`
}

// IsActive reports whether the Goal is currently executing.
func (g *GoalState) IsActive() bool {
	return g != nil && g.Status == GoalRunning
}

// IsResumable reports whether the Goal can be continued with /goal resume.
func (g *GoalState) IsResumable() bool {
	return g != nil && (g.Status == GoalPaused || g.Status == GoalBlocked)
}

// CloneGoalState returns a deep copy of g.
func CloneGoalState(g *GoalState) *GoalState {
	if g == nil {
		return nil
	}
	cp := *g
	if len(g.Criteria) > 0 {
		cp.Criteria = make([]GoalCriterion, len(g.Criteria))
		copy(cp.Criteria, g.Criteria)
	}
	return &cp
}

// LoopKind distinguishes continuous iteration loops from periodic scheduled loops.
type LoopKind string

const (
	LoopKindContinuous LoopKind = "continuous"
	LoopKindPeriodic   LoopKind = "periodic"
)

// LoopStatus represents the lifecycle state of a /loop run.
type LoopStatus string

const (
	LoopIdle      LoopStatus = ""
	LoopRunning   LoopStatus = "running"
	LoopWaiting   LoopStatus = "waiting"
	LoopPaused    LoopStatus = "paused"
	LoopCompleted LoopStatus = "completed"
	LoopFailed    LoopStatus = "failed"
	LoopCancelled LoopStatus = "cancelled"
)

// LoopConfig configures a continuous or periodic /loop run.
type LoopConfig struct {
	Prompt        string        `json:"prompt"`
	Kind          LoopKind      `json:"kind"`
	Interval      time.Duration `json:"interval,omitempty"`
	MaxIterations int           `json:"maxIterations,omitempty"`
	UntilCmd      string        `json:"untilCmd,omitempty"`
	UntilMatch    string        `json:"untilMatch,omitempty"`
	FreshContext  bool          `json:"freshContext,omitempty"`
	MaxCostUSD    float64       `json:"maxCostUsd,omitempty"`
	Timeout       time.Duration `json:"timeout,omitempty"`
	Cooldown      time.Duration `json:"cooldown,omitempty"`
}

// LoopState tracks runtime progress for an active or recent Loop.
type LoopState struct {
	ID                string     `json:"id"`
	Config            LoopConfig `json:"config"`
	Status            LoopStatus `json:"status"`
	Iteration         int        `json:"iteration"`
	LastOutcome       string     `json:"lastOutcome,omitempty"`
	LastSummary       string     `json:"lastSummary,omitempty"`
	LastUntilOut      string     `json:"lastUntilOut,omitempty"`
	LastError         string     `json:"lastError,omitempty"`
	ConsecutiveErrors int        `json:"consecutiveErrors,omitempty"`
	StartedAt         time.Time  `json:"startedAt"`
	LastRunAt         time.Time  `json:"lastRunAt,omitempty"`
	NextRunAt         time.Time  `json:"nextRunAt,omitempty"`
	TotalCostNano     int64      `json:"totalCostNano,omitempty"`
}

// IsActive reports whether the Loop is currently running, waiting, or paused.
func (l *LoopState) IsActive() bool {
	return l != nil && (l.Status == LoopRunning || l.Status == LoopWaiting || l.Status == LoopPaused)
}

// CloneLoopState returns a shallow copy of l.
func CloneLoopState(l *LoopState) *LoopState {
	if l == nil {
		return nil
	}
	cp := *l
	return &cp
}

// SessionSummary summarizes a saved session on disk for History browsing.
type SessionSummary struct {
	SessionID      string
	Title          string
	CustomTitle    bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
	NodeCount      int
	MessageCount   int
	TurnCount      int
	LeafID         string
	Provider       string
	Model          string
	Mode           string
	TotalCostUSD   float64
	PreviewSnippet string
}

// SessionSearchOptions configures full-text search across persisted Native Agent sessions.
type SessionSearchOptions struct {
	BaseDir       string
	WorkspaceKey  string
	AllWorkspaces bool
	Query         string
	Regex         bool
	Role          string // "", "user", "assistant", "tool", "thinking"
	Since         time.Time
	Limit         int
}

// SessionSearchHit represents one matching saved session with its best snippet.
type SessionSearchHit struct {
	SessionID     string    `json:"sessionId"`
	WorkspaceHash string    `json:"workspaceHash,omitempty"`
	Title         string    `json:"title"`
	Model         string    `json:"model,omitempty"`
	Mode          string    `json:"mode,omitempty"`
	MatchedRole   string    `json:"matchedRole,omitempty"`
	MatchedTool   string    `json:"matchedTool,omitempty"`
	Snippet       string    `json:"snippet"`
	MatchCount    int       `json:"matchCount"`
	Timestamp     time.Time `json:"timestamp,omitempty"`
	UpdatedAt     time.Time `json:"updatedAt,omitempty"`
	Score         int       `json:"score"`
	Source        string    `json:"source"` // "native"
}

// QueuedInput is a user message submitted while a turn is running (steering / follow-up).
type QueuedInput struct {
	Text         string
	ExtraContext []string
	Labels       []string
	Meta         any
}

// PromptOptions configures one user turn submitted to a session.
type PromptOptions struct {
	ExtraContext     []string
	FocusPaths       []string
	Images           []ContentPart
	KeywordQuery     string
	SkipTaskGuide    bool
	SkipRelatedFiles bool
}
