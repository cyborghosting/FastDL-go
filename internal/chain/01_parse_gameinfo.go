package chain

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"

	keyvalues "github.com/galaco/KeyValues"
)

type GameInfoState struct {
	Updated bool
	KV      *keyvalues.KeyValue

	hash [sha256.Size]byte
}

type ParseGameInfo struct {
	next Handler
}

func (g *ParseGameInfo) Handle(state *State) {
	if g.next != nil {
		defer g.next.Handle(state)
	}

	state.GameInfo.Updated = false

	_, ok := state.Dictionary["gameinfo_path"]
	if !ok {
		g.clear(state)
		return
	}

	p := filepath.Join(state.InstallationPath, state.Dictionary["gameinfo_path"], "gameinfo.txt")
	data, err := os.ReadFile(p)
	if err != nil {
		g.clear(state)
		return
	}

	hash := sha256.Sum256(data)
	if state.GameInfo.KV != nil && hash == state.GameInfo.hash {
		return
	}

	r := keyvalues.NewReader(bytes.NewReader(data))
	kv, err := r.Read()
	if err != nil {
		g.clear(state)
		return
	}

	state.GameInfo.Updated = true
	state.GameInfo.hash = hash
	state.GameInfo.KV = &kv
}

func (g *ParseGameInfo) SetNext(next Handler) {
	g.next = next
}

func (g *ParseGameInfo) clear(state *State) {
	state.GameInfo.Updated = true
	state.GameInfo.hash = [sha256.Size]byte{}
	state.GameInfo.KV = nil
}
