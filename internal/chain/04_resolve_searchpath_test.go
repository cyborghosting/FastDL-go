package chain

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestResolveSearchPath_SymlinksAndWildcards(t *testing.T) {
	root := t.TempDir()
	searchDir := filepath.Join(root, "custom")
	externalDir := filepath.Join(root, "external")
	externalTarget := filepath.Join(externalDir, "mod_ext")
	externalFile := filepath.Join(externalDir, "mod_file.txt")

	for _, d := range []string{
		searchDir,
		externalTarget,
		filepath.Join(searchDir, "Mod_Real"),
	} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	for _, f := range []string{
		externalFile,
		filepath.Join(searchDir, "mod_regular"),
	} {
		if err := os.WriteFile(f, []byte("test"), 0644); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}

	symlinks := []struct {
		link   string
		target string
	}{
		{filepath.Join(searchDir, "mod_link_ext"), externalTarget},
		{filepath.Join(searchDir, "mod_link_rel"), filepath.Join("..", "external", "mod_ext")},
		{filepath.Join(searchDir, "mod_link_chain"), filepath.Join(searchDir, "mod_link_ext")},
		{filepath.Join(searchDir, "mod_link_broken"), filepath.Join(root, "missing")},
		{filepath.Join(searchDir, "mod_link_file"), externalFile},
		{filepath.Join(searchDir, "mod_link_loop"), filepath.Join(searchDir, "mod_link_loop")},
		{filepath.Join(searchDir, "other_link"), externalTarget},
	}

	for _, sl := range symlinks {
		if err := os.Symlink(sl.target, sl.link); err != nil {
			t.Fatalf("symlink %s -> %s: %v", sl.link, sl.target, err)
		}
	}

	r := &ResolveSearchPath{}

	t.Run("wildcard case-insensitive and symlinks", func(t *testing.T) {
		res := r.collectLocations(filepath.Join(searchDir, "mod_*"))
		want := []string{
			filepath.Join(searchDir, "Mod_Real"),
			filepath.Join(searchDir, "mod_link_chain"),
			filepath.Join(searchDir, "mod_link_ext"),
			filepath.Join(searchDir, "mod_link_rel"),
		}
		if !slices.Equal(res.Locations, want) {
			t.Fatalf("got %v, want %v", res.Locations, want)
		}
	})

	t.Run("star dot star wildcard matches all dirs", func(t *testing.T) {
		res := r.collectLocations(filepath.Join(searchDir, "*.*"))
		want := []string{
			filepath.Join(searchDir, "Mod_Real"),
			filepath.Join(searchDir, "mod_link_chain"),
			filepath.Join(searchDir, "mod_link_ext"),
			filepath.Join(searchDir, "mod_link_rel"),
			filepath.Join(searchDir, "other_link"),
		}
		if !slices.Equal(res.Locations, want) {
			t.Fatalf("got %v, want %v", res.Locations, want)
		}
	})

	t.Run("direct symlink to dir", func(t *testing.T) {
		loc := filepath.Join(searchDir, "mod_link_ext")
		res := r.collectLocations(loc)
		if !slices.Equal(res.Locations, []string{loc}) {
			t.Fatalf("got %v, want [%s]", res.Locations, loc)
		}
	})

	t.Run("wildcard in parent dir rejected", func(t *testing.T) {
		res := r.collectLocations(filepath.Join(root, "*", "sub"))
		if len(res.Locations) != 0 {
			t.Fatalf("expected empty locations, got %v", res.Locations)
		}
	})
}

func TestResolveSearchPath_UpdatedDetection(t *testing.T) {
	root := t.TempDir()
	customDir := filepath.Join(root, "custom")
	modA := filepath.Join(customDir, "a")
	if err := os.MkdirAll(modA, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	h := &ResolveSearchPath{}
	state := &State{
		FilteredSearchPath: FilteredSearchPathState{
			Updated:   true,
			Locations: []string{filepath.Join(customDir, "*")},
		},
	}

	// Initial resolve -> Updated=true.
	h.Handle(state)
	if !state.ResolvedSearchPath.Updated {
		t.Fatalf("expected Updated=true on initial resolve")
	}

	// Adding an unrelated regular file (.vpk) inside customDir changes dir mtime
	// but does NOT change resolved directory locations -> Updated must stay false.
	state.FilteredSearchPath.Updated = false
	if err := os.WriteFile(filepath.Join(customDir, "pack.vpk"), []byte("vpk"), 0644); err != nil {
		t.Fatalf("write vpk: %v", err)
	}
	h.Handle(state)
	if state.ResolvedSearchPath.Updated {
		t.Fatalf("expected Updated=false when only non-directory file was added")
	}

	// Adding a new directory symlink -> Updated=true.
	extDir := filepath.Join(root, "ext")
	if err := os.MkdirAll(extDir, 0755); err != nil {
		t.Fatalf("mkdir ext: %v", err)
	}
	linkB := filepath.Join(customDir, "b")
	if err := os.Symlink(extDir, linkB); err != nil {
		t.Fatalf("symlink b: %v", err)
	}
	h.Handle(state)
	if !state.ResolvedSearchPath.Updated {
		t.Fatalf("expected Updated=true after adding symlink dir")
	}
	want := []string{modA, linkB}
	if !slices.Equal(state.ResolvedSearchPath.Resolutions[0].Locations, want) {
		t.Fatalf("got %v, want %v", state.ResolvedSearchPath.Resolutions[0].Locations, want)
	}

	// Breaking the symlink target -> Updated=true and symlink removed.
	if err := os.Remove(extDir); err != nil {
		t.Fatalf("remove ext: %v", err)
	}
	h.Handle(state)
	if !state.ResolvedSearchPath.Updated {
		t.Fatalf("expected Updated=true after symlink broke")
	}
	if !slices.Equal(state.ResolvedSearchPath.Resolutions[0].Locations, []string{modA}) {
		t.Fatalf("got %v, want [%s]", state.ResolvedSearchPath.Resolutions[0].Locations, modA)
	}

	// Nil FilteredSearchPath clears resolutions.
	state.FilteredSearchPath.Locations = nil
	h.Handle(state)
	if !state.ResolvedSearchPath.Updated || state.ResolvedSearchPath.Resolutions != nil {
		t.Fatalf("expected resolutions cleared")
	}
}
