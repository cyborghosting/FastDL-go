package chain

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/spf13/afero"
)

func TestBuildOverlayFs(t *testing.T) {
	root := t.TempDir()
	high := filepath.Join(root, "high")
	low := filepath.Join(root, "low")
	ext := filepath.Join(root, "ext")

	for _, d := range []string{
		filepath.Join(high, "maps"),
		filepath.Join(low, "maps"),
		ext,
	} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	if err := os.WriteFile(filepath.Join(high, "maps", "shared.bsp"), []byte("high-version"), 0644); err != nil {
		t.Fatalf("write high: %v", err)
	}
	if err := os.WriteFile(filepath.Join(low, "maps", "shared.bsp"), []byte("low-version"), 0644); err != nil {
		t.Fatalf("write low shared: %v", err)
	}
	if err := os.WriteFile(filepath.Join(low, "maps", "base_only.bsp"), []byte("base-only"), 0644); err != nil {
		t.Fatalf("write low base_only: %v", err)
	}
	extFile := filepath.Join(ext, "linked.bsp")
	if err := os.WriteFile(extFile, []byte("from-symlink"), 0644); err != nil {
		t.Fatalf("write ext: %v", err)
	}
	if err := os.Symlink(extFile, filepath.Join(high, "maps", "linked.bsp")); err != nil {
		t.Fatalf("symlink file: %v", err)
	}

	state := &State{
		ResolvedSearchPath: ResolvedSearchPathState{
			Updated: true,
			Resolutions: []Resolution{
				{Locations: []string{high}},
				{Locations: []string{low}},
			},
		},
	}

	h := &BuildOverlayFs{}
	h.Handle(state)

	if !state.OverlayFs.Updated || state.OverlayFs.Fs == nil {
		t.Fatalf("expected OverlayFs built and Updated=true")
	}

	// Earlier resolution overrides later resolution.
	got, err := afero.ReadFile(state.OverlayFs.Fs, "/maps/shared.bsp")
	if err != nil || string(got) != "high-version" {
		t.Fatalf("shared.bsp: got (%q, %v), want high-version", got, err)
	}

	// Falls through to lower resolution.
	got, err = afero.ReadFile(state.OverlayFs.Fs, "/maps/base_only.bsp")
	if err != nil || string(got) != "base-only" {
		t.Fatalf("base_only.bsp: got (%q, %v), want base-only", got, err)
	}

	// Symlinked file pointing outside base path is readable.
	got, err = afero.ReadFile(state.OverlayFs.Fs, "/maps/linked.bsp")
	if err != nil || string(got) != "from-symlink" {
		t.Fatalf("linked.bsp: got (%q, %v), want from-symlink", got, err)
	}

	// Read-only enforcement.
	if _, err := state.OverlayFs.Fs.Create("/maps/new.bsp"); !errors.Is(err, syscall.EPERM) {
		t.Fatalf("expected EPERM on Create, got %v", err)
	}

	// Unchanged ResolvedSearchPath skips rebuild.
	state.ResolvedSearchPath.Updated = false
	h.Handle(state)
	if state.OverlayFs.Updated {
		t.Fatalf("expected OverlayFs.Updated=false when ResolvedSearchPath unchanged")
	}

	// Empty resolutions yields empty readable fs.
	state.ResolvedSearchPath.Updated = true
	state.ResolvedSearchPath.Resolutions = nil
	h.Handle(state)
	if !state.OverlayFs.Updated || state.OverlayFs.Fs == nil {
		t.Fatalf("expected empty OverlayFs on nil resolutions")
	}
	if _, err := state.OverlayFs.Fs.Stat("/maps/shared.bsp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist on empty fs, got %v", err)
	}
}
