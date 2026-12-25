package appport

import (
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
