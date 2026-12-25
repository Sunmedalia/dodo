package tui

import (
	"context"

	"dodo/internal/agent/contract"
	"dodo/internal/agent/skills"
	"dodo/internal/config"
	gitservice "dodo/internal/git"
	"dodo/internal/group"
	"dodo/internal/inbox"
	o "dodo/internal/orchestration"
	"dodo/internal/server"
	"dodo/internal/toolpath"
)

type fakeGroupPort struct {
	GroupPort
	groups       map[string]group.Group
	members      map[string][]group.Member
	updatedTopic string
	unarchived   string
	version      uint64
}

func (f *fakeGroupPort) UnarchiveGroup(id string) (group.Group, error) {
	f.unarchived = id
	return f.groups[id], nil
}
func (f *fakeGroupPort) GetGroup(ref string) (group.Group, error) {
	return f.groups[ref], nil
}
func (f *fakeGroupPort) UpdateGroupTopic(ref, topic string) (group.Group, error) {
	g := f.groups[ref]
	g.Topic = topic
	f.updatedTopic = topic
	return g, nil
}
func (f *fakeGroupPort) ListMembers(ref string) ([]group.Member, error) {
	return f.members[ref], nil
}
func (f *fakeGroupPort) StoreVersion() (uint64, error) { return f.version, nil }

type fakeGitPort struct {
	GitPort
	branches     []gitservice.Branch
	snapCalls    int
	snapshotResp gitservice.WorktreeSnapshot
}

func (f *fakeGitPort) Branches(context.Context, string) ([]gitservice.Branch, error) {
	return f.branches, nil
}
func (f *fakeGitPort) SnapshotWorktreeChanges(context.Context, string) (gitservice.WorktreeSnapshot, error) {
	f.snapCalls++
	return f.snapshotResp, nil
}

type fakeInboxPort struct {
	InboxPort
	latestID uint64
	msgs     []inbox.Message
}

func (f *fakeInboxPort) LatestNotice() (uint64, *inbox.Message) {
	if len(f.msgs) == 0 {
		return f.latestID, nil
	}
	m := f.msgs[0]
	return f.latestID, &m
}
func (f *fakeInboxPort) List(inbox.Filter) []inbox.Message { return f.msgs }

type fakeCatalogPort struct {
	CatalogPort
	mcps   []config.DiscoveredMCPServer
	skills *skills.Catalog
}

func (f *fakeCatalogPort) DiscoverWorkspaceMCP(context.Context, string, bool) []config.DiscoveredMCPServer {
	return f.mcps
}
func (f *fakeCatalogPort) DiscoverSkills(context.Context, skills.DiscoverOptions) *skills.Catalog {
	return f.skills
}
func (f *fakeCatalogPort) FetchModels(context.Context, string, config.LLMProviderConfig, string, string) ([]contract.RemoteModel, error) {
	return []contract.RemoteModel{{ID: "m1"}}, nil
}
func (f *fakeCatalogPort) ResolveModelInfo(string, config.LLMProviderConfig) contract.ModelInfo {
	return contract.ModelInfo{}
}
func (f *fakeCatalogPort) ToolResolver() *toolpath.Resolver { return nil }

type fakeOrchestrationPort struct {
	OrchestrationPort
	calls []o.Request
}

func (f *fakeOrchestrationPort) Orchestrate(_ context.Context, req o.Request) (o.Response, error) {
	f.calls = append(f.calls, req)
	return o.Response{RunID: "r1"}, nil
}

type fakeDaemonHostPort struct {
	DaemonHostPort
	dirtyCalls    int
	shutdownCalls int
}

func (f *fakeDaemonHostPort) MarkSessionDirty()    { f.dirtyCalls++ }
func (f *fakeDaemonHostPort) RequestShutdown(bool) { f.shutdownCalls++ }
func (f *fakeDaemonHostPort) SetUIHooks(server.DaemonUIHooks) {
}
