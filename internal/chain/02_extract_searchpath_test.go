package chain

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	keyvalues "github.com/galaco/KeyValues"
)

func mustParseKV(t *testing.T, raw string) *keyvalues.KeyValue {
	t.Helper()
	r := keyvalues.NewReader(strings.NewReader(raw))
	kv, err := r.Read()
	if err != nil {
		t.Fatalf("parse kv: %v", err)
	}
	return &kv
}

func TestExtractSearchPath(t *testing.T) {
	install := filepath.Join(string(filepath.Separator), "srv", "tf2")
	absBase := filepath.Join(string(filepath.Separator), "mnt", "shared")
	absDirect := filepath.Join(string(filepath.Separator), "opt", "maps")

	raw := `"GameInfo"
{
	FileSystem
	{
		SearchPaths
		{
			Game+Mod "|gameinfo_path|custom/*"
			game+mod+vpk "tf/tf2_misc.vpk"
			mod "|shared|assets"
			mod "` + absDirect + `"
			mod "|unknown_token|foo"
		}
	}
}
`

	state := &State{
		InstallationPath: install,
		Dictionary: map[string]string{
			"gameinfo_path": "tf",
			"shared":        absBase,
		},
		GameInfo: GameInfoState{
			Updated: true,
			KV:      mustParseKV(t, raw),
		},
	}

	h := &ExtractSearchPath{}
	h.Handle(state)

	if !state.SearchPath.Updated {
		t.Fatalf("expected SearchPath.Updated=true")
	}
	want := []SearchPath{
		{IDs: []string{"game", "mod"}, Location: filepath.Join(install, "tf", "custom", "*")},
		{IDs: []string{"game", "mod", "vpk"}, Location: filepath.Join(install, "tf", "tf2_misc.vpk")},
		{IDs: []string{"mod"}, Location: filepath.Join(absBase, "assets")},
		{IDs: []string{"mod"}, Location: absDirect},
	}
	if len(state.SearchPath.SearchPaths) != len(want) {
		t.Fatalf("got %d search paths, want %d", len(state.SearchPath.SearchPaths), len(want))
	}
	for i, w := range want {
		got := state.SearchPath.SearchPaths[i]
		if !slices.Equal(got.IDs, w.IDs) || got.Location != w.Location {
			t.Fatalf("entry %d: got %+v, want %+v", i, *got, w)
		}
	}

	// Unchanged GameInfo skips re-extraction.
	state.GameInfo.Updated = false
	h.Handle(state)
	if state.SearchPath.Updated {
		t.Fatalf("expected SearchPath.Updated=false when GameInfo unchanged")
	}

	// Cleared GameInfo clears SearchPaths.
	state.GameInfo.Updated = true
	state.GameInfo.KV = nil
	h.Handle(state)
	if !state.SearchPath.Updated || state.SearchPath.SearchPaths != nil {
		t.Fatalf("expected SearchPaths cleared when KV is nil")
	}
}
