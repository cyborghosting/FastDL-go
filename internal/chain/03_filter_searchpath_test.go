package chain

import (
	"slices"
	"testing"
)

func TestFilterSearchPath(t *testing.T) {
	state := &State{
		SearchPath: SearchPathState{
			Updated: true,
			SearchPaths: []*SearchPath{
				{IDs: []string{"game", "mod"}, Location: "/srv/tf/custom/*"},
				{IDs: []string{"game", "mod", "vpk"}, Location: "/srv/tf/tf2_misc"},
				{IDs: []string{"game", "mod"}, Location: "/srv/tf/tf2_textures.vpk"},
				{IDs: []string{"game"}, Location: "/srv/hl2"},
				{IDs: []string{"mod"}, Location: "/srv/tf"},
			},
		},
	}

	h := &FilterSearchPath{}
	h.Handle(state)

	if !state.FilteredSearchPath.Updated {
		t.Fatalf("expected FilteredSearchPath.Updated=true")
	}
	want := []string{"/srv/tf/custom/*", "/srv/tf"}
	if !slices.Equal(state.FilteredSearchPath.Locations, want) {
		t.Fatalf("got %v, want %v", state.FilteredSearchPath.Locations, want)
	}

	// Unchanged SearchPath skips re-filtering.
	state.SearchPath.Updated = false
	h.Handle(state)
	if state.FilteredSearchPath.Updated {
		t.Fatalf("expected FilteredSearchPath.Updated=false when SearchPath unchanged")
	}

	// Nil SearchPaths clears FilteredSearchPath.
	state.SearchPath.Updated = true
	state.SearchPath.SearchPaths = nil
	h.Handle(state)
	if !state.FilteredSearchPath.Updated || state.FilteredSearchPath.Locations != nil {
		t.Fatalf("expected FilteredSearchPath cleared")
	}
}
