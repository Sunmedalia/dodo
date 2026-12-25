package appport

import (
	"context"
	"reflect"
	"testing"
)

func TestLayoutCommandPortCompositionMethodSet(t *testing.T) {
	t.Parallel()
	wsType := reflect.TypeOf((*WorkspaceCommandPort)(nil)).Elem()
	tabType := reflect.TypeOf((*TabCommandPort)(nil)).Elem()
	paneType := reflect.TypeOf((*PaneLayoutCommandPort)(nil)).Elem()
	layoutType := reflect.TypeOf((*LayoutCommandPort)(nil)).Elem()

	if wsType.NumMethod() != 4 {
		t.Fatalf("WorkspaceCommandPort methods = %d, want 4", wsType.NumMethod())
	}
	if tabType.NumMethod() != 4 {
		t.Fatalf("TabCommandPort methods = %d, want 4", tabType.NumMethod())
	}
	if paneType.NumMethod() != 12 {
		t.Fatalf("PaneLayoutCommandPort methods = %d, want 12", paneType.NumMethod())
	}
	if layoutType.NumMethod() != 20 {
		t.Fatalf("LayoutCommandPort methods = %d, want 20", layoutType.NumMethod())
	}

	if !layoutType.Implements(wsType) {
		t.Fatal("LayoutCommandPort must implement WorkspaceCommandPort")
	}
	if !layoutType.Implements(tabType) {
		t.Fatal("LayoutCommandPort must implement TabCommandPort")
	}
	if !layoutType.Implements(paneType) {
		t.Fatal("LayoutCommandPort must implement PaneLayoutCommandPort")
	}
}

// stubWorkbenchClient satisfies all 17 sub-port interfaces via embedded nil
// interfaces solely for testing WorkbenchClient completeness mechanics.
type stubWorkbenchClient struct {
	WorkspaceQueryPort
	LayoutCommandPort
	AgentSessionPort
	ApprovalPort
	ReviewPort
	TaskPort
	TerminalIOPort
	EventStreamPort
	DiagnosticsPort
	SessionRestorePort
	InboxPort
	GroupPort
	GroupMemberPort
	ScriptsPort
	FilesPort
	GitPort
	ConfigPort
	TerminalStreamPort
	AgentStreamPort
	WorkbenchSurfacePort
}

func fullStubWorkbenchClient() WorkbenchClient {
	s := &stubWorkbenchClient{}
	return WorkbenchClient{
		Queries:        s,
		Layout:         s,
		Agent:          s,
		Approvals:      s,
		Review:         s,
		Tasks:          s,
		Terminal:       s,
		Events:         s,
		Diagnostics:    s,
		Restore:        s,
		Inbox:          s,
		Groups:         s,
		GroupMembers:   s,
		Scripts:        s,
		Files:          s,
		Git:            s,
		Config:         s,
		TerminalStream: s,
		AgentStream:    s,
		Surface:        s,
	}
}

func TestWorkbenchClientCompletenessAndPortInvariants(t *testing.T) {
	t.Parallel()

	wbType := reflect.TypeOf(WorkbenchClient{})
	if wbType.NumField() != 20 {
		t.Fatalf("WorkbenchClient field count = %d, want 20", wbType.NumField())
	}

	var expectedRequired []string
	optionalStreamFields := map[string]bool{
		"TerminalStream": true,
		"AgentStream":    true,
		"Surface":        true,
	}
	ctxType := reflect.TypeOf((*context.Context)(nil)).Elem()
	errType := reflect.TypeOf((*error)(nil)).Elem()

	for i := 0; i < wbType.NumField(); i++ {
		f := wbType.Field(i)
		if !optionalStreamFields[f.Name] {
			expectedRequired = append(expectedRequired, f.Name)
		}
		if f.Type.Kind() != reflect.Interface {
			t.Fatalf("WorkbenchClient.%s must be an interface, got %s", f.Name, f.Type.Kind())
		}
		if f.Type.NumMethod() == 0 || f.Type.NumMethod() > 20 {
			t.Fatalf("WorkbenchClient.%s method count = %d, want 1..20", f.Name, f.Type.NumMethod())
		}
		// Every port method must take context.Context as first argument and return error as final result.
		for m := 0; m < f.Type.NumMethod(); m++ {
			meth := f.Type.Method(m)
			if meth.Type.NumIn() == 0 || meth.Type.In(0) != ctxType {
				t.Fatalf("%s.%s must accept context.Context as first parameter", f.Type.Name(), meth.Name)
			}
			if meth.Type.NumOut() == 0 || meth.Type.Out(meth.Type.NumOut()-1) != errType {
				t.Fatalf("%s.%s must return error as last result", f.Type.Name(), meth.Name)
			}
		}
	}

	// Zero-value WorkbenchClient reports required fields in declaration order.
	var empty WorkbenchClient
	if empty.Complete() {
		t.Fatal("empty WorkbenchClient must not report Complete()")
	}
	if got := empty.MissingPorts(); !reflect.DeepEqual(got, expectedRequired) {
		t.Fatalf("empty MissingPorts() = %v, want %v", got, expectedRequired)
	}

	// Fully populated WorkbenchClient reports Complete() == true and no missing ports.
	full := fullStubWorkbenchClient()
	if !full.Complete() {
		t.Fatalf("full WorkbenchClient must report Complete(), missing=%v", full.MissingPorts())
	}
	if missing := full.MissingPorts(); len(missing) != 0 {
		t.Fatalf("full WorkbenchClient MissingPorts() = %v, want empty", missing)
	}

	// Clearing any single required sub-port makes Complete() false and reports exactly that field.
	for i := 0; i < wbType.NumField(); i++ {
		fieldName := wbType.Field(i).Name
		if optionalStreamFields[fieldName] {
			continue
		}
		partial := fullStubWorkbenchClient()
		v := reflect.ValueOf(&partial).Elem()
		v.Field(i).Set(reflect.Zero(wbType.Field(i).Type))
		if partial.Complete() {
			t.Fatalf("WorkbenchClient without %s must not be Complete()", fieldName)
		}
		if got := partial.MissingPorts(); !reflect.DeepEqual(got, []string{fieldName}) {
			t.Fatalf("WorkbenchClient without %s: MissingPorts() = %v, want [%s]", fieldName, got, fieldName)
		}
	}
}

func TestEventEnvelopeResyncSemantics(t *testing.T) {
	t.Parallel()

	if EventTypeResyncRequired != "events.resync_required" {
		t.Fatalf("EventTypeResyncRequired = %q", EventTypeResyncRequired)
	}
	if ResyncReasonDaemonChanged != "daemon_changed" ||
		ResyncReasonSeqGap != "seq_gap" ||
		ResyncReasonBufferOverflow != "client_buffer_overflow" {
		t.Fatalf("unexpected resync reason constants: %q %q %q",
			ResyncReasonDaemonChanged, ResyncReasonSeqGap, ResyncReasonBufferOverflow)
	}

	normal := EventEnvelope{Seq: 10, Type: "pane.output", Text: "hello"}
	if normal.NeedsResync() {
		t.Fatal("normal event must not trigger NeedsResync")
	}
	byFlag := EventEnvelope{Seq: 11, Type: "pane.output", ResyncRequired: true, ResyncReason: ResyncReasonBufferOverflow}
	if !byFlag.NeedsResync() {
		t.Fatal("event with ResyncRequired=true must trigger NeedsResync")
	}
	byType := EventEnvelope{Seq: 12, Type: EventTypeResyncRequired, ResyncReason: ResyncReasonSeqGap}
	if !byType.NeedsResync() {
		t.Fatal("event with EventTypeResyncRequired must trigger NeedsResync")
	}
}
