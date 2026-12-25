package workspace

import (
	"reflect"
	"testing"
)

func TestGitBackendSubInterfaceComposition(t *testing.T) {
	t.Parallel()
	subTypes := []struct {
		name string
		typ  reflect.Type
		want int
	}{
		{"GitStatusBackend", reflect.TypeOf((*GitStatusBackend)(nil)).Elem(), 1},
		{"GitBranchBackend", reflect.TypeOf((*GitBranchBackend)(nil)).Elem(), 8},
		{"GitStagingBackend", reflect.TypeOf((*GitStagingBackend)(nil)).Elem(), 12},
		{"GitHistoryBackend", reflect.TypeOf((*GitHistoryBackend)(nil)).Elem(), 8},
		{"GitPRBackend", reflect.TypeOf((*GitPRBackend)(nil)).Elem(), 11},
		{"GitIssueBackend", reflect.TypeOf((*GitIssueBackend)(nil)).Elem(), 7},
		{"GitDiffBackend", reflect.TypeOf((*GitDiffBackend)(nil)).Elem(), 2},
	}

	gitType := reflect.TypeOf((*GitBackend)(nil)).Elem()
	localType := reflect.TypeOf((*LocalBackend)(nil))
	total := 0
	for _, st := range subTypes {
		if got := st.typ.NumMethod(); got != st.want {
			t.Fatalf("%s methods = %d, want %d", st.name, got, st.want)
		}
		total += st.want
		if !gitType.Implements(st.typ) {
			t.Fatalf("GitBackend must implement %s", st.name)
		}
		if !localType.Implements(st.typ) {
			t.Fatalf("*LocalBackend must implement %s", st.name)
		}
	}
	if got := gitType.NumMethod(); got != total || got != 49 {
		t.Fatalf("GitBackend total methods = %d, want %d (49)", got, total)
	}
}
