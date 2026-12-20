package chain

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const sampleGameInfoV1 = `"GameInfo"
{
	game "TF2"
	FileSystem
	{
		SearchPaths
		{
			game+mod tf/custom/*
			game+mod |gameinfo_path|.
		}
	}
}
`

const sampleGameInfoV2 = `"GameInfo"
{
	game "TF2-v2"
	FileSystem
	{
		SearchPaths
		{
			game+mod tf/custom_v2/*
			game+mod |gameinfo_path|.
		}
	}
}
`

type spyHandler struct {
	calls int
}

func (s *spyHandler) Handle(_ *State) { s.calls++ }
func (s *spyHandler) SetNext(Handler) {}

func TestParseGameInfo_ContentHashAndSymlinks(t *testing.T) {
	root := t.TempDir()
	tfDir := filepath.Join(root, "tf")
	if err := os.MkdirAll(tfDir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	v1 := filepath.Join(root, "gameinfo_v1.txt")
	v2 := filepath.Join(root, "gameinfo_v2.txt")
	v2SameMtime := filepath.Join(root, "gameinfo_v2_same.txt")

	tNow := time.Now().Truncate(time.Second)
	tOlder := tNow.Add(-1 * time.Hour)

	if err := os.WriteFile(v1, []byte(sampleGameInfoV1), 0644); err != nil {
		t.Fatalf("write v1: %v", err)
	}
	if err := os.Chtimes(v1, tNow, tNow); err != nil {
		t.Fatalf("chtimes v1: %v", err)
	}

	if err := os.WriteFile(v2, []byte(sampleGameInfoV2), 0644); err != nil {
		t.Fatalf("write v2: %v", err)
	}
	if err := os.Chtimes(v2, tOlder, tOlder); err != nil {
		t.Fatalf("chtimes v2: %v", err)
	}

	if err := os.WriteFile(v2SameMtime, []byte(sampleGameInfoV1+"\n// comment\n"), 0644); err != nil {
		t.Fatalf("write v2SameMtime: %v", err)
	}
	if err := os.Chtimes(v2SameMtime, tOlder, tOlder); err != nil {
		t.Fatalf("chtimes v2SameMtime: %v", err)
	}

	linkPath := filepath.Join(tfDir, "gameinfo.txt")
	if err := os.Symlink(v1, linkPath); err != nil {
		t.Fatalf("symlink v1: %v", err)
	}

	spy := &spyHandler{}
	h := &ParseGameInfo{}
	h.SetNext(spy)

	state := &State{
		InstallationPath: root,
		Dictionary:       map[string]string{"gameinfo_path": "tf"},
	}

	// First parse succeeds and marks Updated.
	h.Handle(state)
	if !state.GameInfo.Updated || state.GameInfo.KV == nil {
		t.Fatalf("expected initial parse to succeed and set Updated=true")
	}

	// Touching mtime without changing content should NOT trigger reparse.
	tFuture := tNow.Add(1 * time.Hour)
	if err := os.Chtimes(v1, tFuture, tFuture); err != nil {
		t.Fatalf("chtimes v1 future: %v", err)
	}
	h.Handle(state)
	if state.GameInfo.Updated {
		t.Fatalf("expected Updated=false when content hash is unchanged")
	}

	// Repoint symlink to an OLDER mtime file with different content -> must reparse.
	if err := os.Remove(linkPath); err != nil {
		t.Fatalf("remove link: %v", err)
	}
	if err := os.Symlink(v2, linkPath); err != nil {
		t.Fatalf("symlink v2: %v", err)
	}
	h.Handle(state)
	if !state.GameInfo.Updated || state.GameInfo.KV == nil {
		t.Fatalf("expected Updated=true after symlink repointed to older-mtime file")
	}
	gameNode, err := state.GameInfo.KV.Find("game")
	if err != nil {
		t.Fatalf("find game: %v", err)
	}
	gotGame, _ := gameNode.AsString()
	if gotGame != "TF2-v2" {
		t.Fatalf("got game %q, want TF2-v2", gotGame)
	}

	// Repoint symlink to SAME mtime file with different content -> must reparse.
	if err := os.Remove(linkPath); err != nil {
		t.Fatalf("remove link: %v", err)
	}
	if err := os.Symlink(v2SameMtime, linkPath); err != nil {
		t.Fatalf("symlink v2SameMtime: %v", err)
	}
	h.Handle(state)
	if !state.GameInfo.Updated || state.GameInfo.KV == nil {
		t.Fatalf("expected Updated=true after symlink repointed to same-mtime different content")
	}

	if spy.calls != 4 {
		t.Fatalf("expected next handler to be called 4 times, got %d", spy.calls)
	}
}

func TestParseGameInfo_MissingAndRecovery(t *testing.T) {
	root := t.TempDir()
	h := &ParseGameInfo{}

	// Missing gameinfo_path key in dictionary.
	state := &State{
		InstallationPath: root,
		Dictionary:       map[string]string{},
	}
	h.Handle(state)
	if !state.GameInfo.Updated || state.GameInfo.KV != nil {
		t.Fatalf("expected cleared state when gameinfo_path missing")
	}

	// Present dictionary key, missing file.
	state.Dictionary["gameinfo_path"] = "tf"
	h.Handle(state)
	if !state.GameInfo.Updated || state.GameInfo.KV != nil {
		t.Fatalf("expected cleared state when gameinfo.txt missing")
	}

	// Create valid file -> recovers.
	tfDir := filepath.Join(root, "tf")
	if err := os.MkdirAll(tfDir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	p := filepath.Join(tfDir, "gameinfo.txt")
	if err := os.WriteFile(p, []byte(sampleGameInfoV1), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	h.Handle(state)
	if !state.GameInfo.Updated || state.GameInfo.KV == nil {
		t.Fatalf("expected recovery after file created")
	}

	// Remove file -> clears state.
	if err := os.Remove(p); err != nil {
		t.Fatalf("remove: %v", err)
	}
	h.Handle(state)
	if !state.GameInfo.Updated || state.GameInfo.KV != nil {
		t.Fatalf("expected cleared state after file removed")
	}
}
