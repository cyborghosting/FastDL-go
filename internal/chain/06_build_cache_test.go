package chain

import (
	"compress/bzip2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/afero"
)

func readBzip2(t *testing.T, fs afero.Fs, name string) string {
	t.Helper()
	f, err := fs.Open(name)
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	defer f.Close()

	data, err := io.ReadAll(bzip2.NewReader(f))
	if err != nil {
		t.Fatalf("decompress %s: %v", name, err)
	}
	return string(data)
}

func TestBuildCacheFs_EmptyCachePathPassesThrough(t *testing.T) {
	base := afero.NewReadOnlyFs(afero.NewMemMapFs())
	state := &State{
		CachePath: "",
		OverlayFs: OverlayFsState{Updated: true, Fs: base},
	}

	h := &BuildCacheFs{}
	h.Handle(state)

	if !state.CacheFs.Updated || state.CacheFs.Fs != base {
		t.Fatalf("expected empty CachePath to pass through OverlayFs")
	}
}

func TestCacheFs_PrecompressedPriorityAndCacheFallback(t *testing.T) {
	root := t.TempDir()
	gameDir := filepath.Join(root, "game")
	cacheDir := filepath.Join(root, "cache")
	mapsDir := filepath.Join(gameDir, "maps")
	if err := os.MkdirAll(mapsDir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// 1. Raw only (within CompressMaxSize) -> cache fallback compresses on demand
	if err := os.WriteFile(filepath.Join(mapsDir, "small.bsp"), []byte("hello bsp content"), 0644); err != nil {
		t.Fatalf("write small: %v", err)
	}
	// 2. Both raw and user-supplied .bz2 -> user .bz2 takes priority
	if err := os.WriteFile(filepath.Join(mapsDir, "both.bsp"), []byte("raw-content"), 0644); err != nil {
		t.Fatalf("write both.bsp: %v", err)
	}
	bothPreBz2 := filepath.Join(mapsDir, "both.bsp.bz2")
	if err := os.WriteFile(bothPreBz2, []byte("user-precompressed"), 0644); err != nil {
		t.Fatalf("write both.bsp.bz2: %v", err)
	}
	// 3. Oversized raw only (> CompressMaxSize) -> ErrNotExist
	if err := os.WriteFile(filepath.Join(mapsDir, "big.bsp"), []byte(strings.Repeat("x", 1024)), 0644); err != nil {
		t.Fatalf("write big: %v", err)
	}
	// 4. Only .bz2 (no raw) -> serve base .bz2 directly
	if err := os.WriteFile(filepath.Join(mapsDir, "only_bz2.bsp.bz2"), []byte("precompressed-only"), 0644); err != nil {
		t.Fatalf("write only_bz2: %v", err)
	}
	// 5. Directory with .bz2 request -> ErrNotExist
	if err := os.MkdirAll(filepath.Join(mapsDir, "subdir"), 0755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}

	state := &State{
		CachePath:       cacheDir,
		CompressMaxSize: 512,
		OverlayFs: OverlayFsState{
			Updated: true,
			Fs:      afero.NewReadOnlyFs(afero.NewBasePathFs(afero.NewOsFs(), gameDir)),
		},
	}

	h := &BuildCacheFs{}
	h.Handle(state)
	fs := state.CacheFs.Fs

	// Raw only -> on-demand compression
	if got := readBzip2(t, fs, "/maps/small.bsp.bz2"); got != "hello bsp content" {
		t.Fatalf("small.bsp.bz2: got %q, want hello bsp content", got)
	}
	if st, err := fs.Stat("/maps/small.bsp.bz2"); err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		t.Fatalf("stat small.bsp.bz2: got (%v, %v)", st, err)
	}

	// Both raw and user .bz2 -> user .bz2 served directly (Open and Stat)
	gotBoth, err := afero.ReadFile(fs, "/maps/both.bsp.bz2")
	if err != nil || string(gotBoth) != "user-precompressed" {
		t.Fatalf("both.bsp.bz2: got (%q, %v), want user-precompressed", gotBoth, err)
	}
	if st, err := fs.Stat("/maps/both.bsp.bz2"); err != nil || st.Size() != int64(len("user-precompressed")) {
		t.Fatalf("stat both.bsp.bz2: got (%v, %v)", st, err)
	}

	// Oversized raw without base .bz2 -> ErrNotExist
	if _, err := fs.Open("/maps/big.bsp.bz2"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist for oversized file without base .bz2, got %v", err)
	}

	// Only .bz2 in base (no raw) -> serve base .bz2 directly
	gotOnly, err := afero.ReadFile(fs, "/maps/only_bz2.bsp.bz2")
	if err != nil || string(gotOnly) != "precompressed-only" {
		t.Fatalf("only_bz2.bsp.bz2: got (%q, %v), want precompressed-only", gotOnly, err)
	}

	// Directory with .bz2 suffix is rejected.
	if _, err := fs.Open("/maps/subdir.bz2"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist for directory, got %v", err)
	}

	// Read-only enforcement.
	if _, err := fs.OpenFile("/maps/small.bsp.bz2", os.O_WRONLY, 0644); !errors.Is(err, syscall.EPERM) {
		t.Fatalf("expected EPERM for OpenFile write flag, got %v", err)
	}
	if _, err := fs.Create("/maps/x"); !errors.Is(err, syscall.EPERM) {
		t.Fatalf("expected EPERM for Create, got %v", err)
	}
}

func TestCacheFs_SymlinkRollbackAndSameMtimeInvalidation(t *testing.T) {
	root := t.TempDir()
	gameDir := filepath.Join(root, "game")
	cacheDir := filepath.Join(root, "cache")
	extDir := filepath.Join(root, "ext")
	mapsDir := filepath.Join(gameDir, "maps")

	for _, d := range []string{mapsDir, extDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	tNow := time.Now().Truncate(time.Second)
	tOlder := tNow.Add(-2 * time.Hour)

	v1 := filepath.Join(extDir, "v1.bsp")
	v2Older := filepath.Join(extDir, "v2_older.bsp")
	v3SameMtimeAndSize := filepath.Join(extDir, "v3_same.bsp")

	if err := os.WriteFile(v1, []byte("version-1-data"), 0644); err != nil {
		t.Fatalf("write v1: %v", err)
	}
	if err := os.Chtimes(v1, tNow, tNow); err != nil {
		t.Fatalf("chtimes v1: %v", err)
	}

	// Older mtime than v1.
	if err := os.WriteFile(v2Older, []byte("version-2-data"), 0644); err != nil {
		t.Fatalf("write v2: %v", err)
	}
	if err := os.Chtimes(v2Older, tOlder, tOlder); err != nil {
		t.Fatalf("chtimes v2: %v", err)
	}

	// Exact same mtime AND exact same byte length as v2Older, different inode.
	if err := os.WriteFile(v3SameMtimeAndSize, []byte("version-3-data"), 0644); err != nil {
		t.Fatalf("write v3: %v", err)
	}
	if err := os.Chtimes(v3SameMtimeAndSize, tOlder, tOlder); err != nil {
		t.Fatalf("chtimes v3: %v", err)
	}

	link := filepath.Join(mapsDir, "de_dust2.bsp")
	if err := os.Symlink(v1, link); err != nil {
		t.Fatalf("symlink v1: %v", err)
	}

	state := &State{
		CachePath:       cacheDir,
		CompressMaxSize: 1024 * 1024,
		OverlayFs: OverlayFsState{
			Updated: true,
			Fs:      afero.NewReadOnlyFs(afero.NewBasePathFs(afero.NewOsFs(), gameDir)),
		},
	}

	h := &BuildCacheFs{}
	h.Handle(state)
	fs := state.CacheFs.Fs

	if got := readBzip2(t, fs, "/maps/de_dust2.bsp.bz2"); got != "version-1-data" {
		t.Fatalf("v1: got %q", got)
	}

	// Repoint symlink to older-mtime file -> cache must serve new version.
	if err := os.Remove(link); err != nil {
		t.Fatalf("remove link: %v", err)
	}
	if err := os.Symlink(v2Older, link); err != nil {
		t.Fatalf("symlink v2: %v", err)
	}
	if got := readBzip2(t, fs, "/maps/de_dust2.bsp.bz2"); got != "version-2-data" {
		t.Fatalf("v2Older: got %q, want version-2-data", got)
	}

	// Repoint symlink to same-mtime, same-size file -> different inode produces distinct cache key.
	if err := os.Remove(link); err != nil {
		t.Fatalf("remove link: %v", err)
	}
	if err := os.Symlink(v3SameMtimeAndSize, link); err != nil {
		t.Fatalf("symlink v3: %v", err)
	}
	if got := readBzip2(t, fs, "/maps/de_dust2.bsp.bz2"); got != "version-3-data" {
		t.Fatalf("v3SameMtimeAndSize: got %q, want version-3-data", got)
	}
}

func TestCacheFs_PreExistingBz2InCacheDirPreserved(t *testing.T) {
	root := t.TempDir()
	gameDir := filepath.Join(root, "game")
	cacheDir := filepath.Join(root, "cache")
	modelsDir := filepath.Join(gameDir, "models")
	cacheModelsDir := filepath.Join(cacheDir, "models")

	for _, d := range []string{modelsDir, cacheModelsDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	if err := os.WriteFile(filepath.Join(modelsDir, "demo.mdl"), []byte("new-demo-mdl"), 0644); err != nil {
		t.Fatalf("write demo.mdl: %v", err)
	}
	existingBz2 := filepath.Join(cacheModelsDir, "demo.mdl.bz2")
	if err := os.WriteFile(existingBz2, []byte("pre-existing"), 0644); err != nil {
		t.Fatalf("write existing bz2: %v", err)
	}

	state := &State{
		CachePath:       cacheDir,
		CompressMaxSize: 1024 * 1024,
		OverlayFs: OverlayFsState{
			Updated: true,
			Fs:      afero.NewReadOnlyFs(afero.NewBasePathFs(afero.NewOsFs(), gameDir)),
		},
	}

	h := &BuildCacheFs{}
	h.Handle(state)

	if got := readBzip2(t, state.CacheFs.Fs, "/models/demo.mdl.bz2"); got != "new-demo-mdl" {
		t.Fatalf("got %q, want new-demo-mdl", got)
	}
	if _, err := os.Stat(existingBz2); err != nil {
		t.Fatalf("expected pre-existing demo.mdl.bz2 in cache dir to remain untouched, err=%v", err)
	}
}

func TestCacheFs_OverlayShadowAndUnshadow(t *testing.T) {
	root := t.TempDir()
	highDir := filepath.Join(root, "high")
	lowDir := filepath.Join(root, "low")
	cacheDir := filepath.Join(root, "cache")

	for _, d := range []string{filepath.Join(highDir, "maps"), filepath.Join(lowDir, "maps")} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	tNow := time.Now().Truncate(time.Second)
	tOlder := tNow.Add(-3 * time.Hour)

	lowMap := filepath.Join(lowDir, "maps", "cp_badlands.bsp")
	highMap := filepath.Join(highDir, "maps", "cp_badlands.bsp")

	if err := os.WriteFile(lowMap, []byte("stock-map"), 0644); err != nil {
		t.Fatalf("write low: %v", err)
	}
	if err := os.Chtimes(lowMap, tOlder, tOlder); err != nil {
		t.Fatalf("chtimes low: %v", err)
	}

	if err := os.WriteFile(highMap, []byte("patched-map"), 0644); err != nil {
		t.Fatalf("write high: %v", err)
	}
	if err := os.Chtimes(highMap, tNow, tNow); err != nil {
		t.Fatalf("chtimes high: %v", err)
	}

	buildOverlay := &BuildOverlayFs{}
	buildCache := &BuildCacheFs{}
	buildOverlay.SetNext(buildCache)

	state := &State{
		CachePath:       cacheDir,
		CompressMaxSize: 1024 * 1024,
		ResolvedSearchPath: ResolvedSearchPathState{
			Updated: true,
			Resolutions: []Resolution{
				{Locations: []string{highDir}},
				{Locations: []string{lowDir}},
			},
		},
	}

	buildOverlay.Handle(state)

	if got := readBzip2(t, state.CacheFs.Fs, "/maps/cp_badlands.bsp.bz2"); got != "patched-map" {
		t.Fatalf("expected patched-map, got %q", got)
	}

	// Remove higher-priority override -> reverts to older stock-map.
	if err := os.Remove(highMap); err != nil {
		t.Fatalf("remove highMap: %v", err)
	}

	if got := readBzip2(t, state.CacheFs.Fs, "/maps/cp_badlands.bsp.bz2"); got != "stock-map" {
		t.Fatalf("expected stock-map after removing override, got %q", got)
	}
}

func TestCacheFs_ConcurrentCompression(t *testing.T) {
	root := t.TempDir()
	gameDir := filepath.Join(root, "game")
	cacheDir := filepath.Join(root, "cache")
	mapsDir := filepath.Join(gameDir, "maps")
	if err := os.MkdirAll(mapsDir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	payload := strings.Repeat("concurrent-payload-", 4096)
	if err := os.WriteFile(filepath.Join(mapsDir, "pl_upward.bsp"), []byte(payload), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	state := &State{
		CachePath:       cacheDir,
		CompressMaxSize: 1024 * 1024,
		OverlayFs: OverlayFsState{
			Updated: true,
			Fs:      afero.NewReadOnlyFs(afero.NewBasePathFs(afero.NewOsFs(), gameDir)),
		},
	}

	h := &BuildCacheFs{}
	h.Handle(state)
	fs := state.CacheFs.Fs

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f, err := fs.Open("/maps/pl_upward.bsp.bz2")
			if err != nil {
				errs <- err
				return
			}
			defer f.Close()
			got, err := io.ReadAll(bzip2.NewReader(f))
			if err != nil {
				errs <- err
				return
			}
			if string(got) != payload {
				errs <- errors.New("decompressed payload mismatch")
			}
		}()
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent read failed: %v", err)
	}
}

func TestFullChain_EndToEndWithSymlinks(t *testing.T) {
	root := t.TempDir()
	install := filepath.Join(root, "install")
	tfDir := filepath.Join(install, "tf")
	customDir := filepath.Join(tfDir, "custom")
	extMod := filepath.Join(root, "external_mod")
	cacheDir := filepath.Join(root, "cache")

	for _, d := range []string{
		filepath.Join(tfDir, "maps"),
		customDir,
		filepath.Join(extMod, "maps"),
	} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	if err := os.WriteFile(filepath.Join(tfDir, "gameinfo.txt"), []byte(sampleGameInfoV1), 0644); err != nil {
		t.Fatalf("write gameinfo: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tfDir, "maps", "m.bsp"), []byte("base-m"), 0644); err != nil {
		t.Fatalf("write base m: %v", err)
	}
	if err := os.WriteFile(filepath.Join(extMod, "maps", "m.bsp"), []byte("symlink-mod-m"), 0644); err != nil {
		t.Fatalf("write ext m: %v", err)
	}
	if err := os.Symlink(extMod, filepath.Join(customDir, "my_linked_mod")); err != nil {
		t.Fatalf("symlink mod: %v", err)
	}

	buildCache := &BuildCacheFs{}
	buildOverlay := &BuildOverlayFs{}
	buildOverlay.SetNext(buildCache)
	resolve := &ResolveSearchPath{}
	resolve.SetNext(buildOverlay)
	filter := &FilterSearchPath{}
	filter.SetNext(resolve)
	extract := &ExtractSearchPath{}
	extract.SetNext(filter)
	parse := &ParseGameInfo{}
	parse.SetNext(extract)

	state := &State{
		InstallationPath: install,
		Dictionary:       map[string]string{"gameinfo_path": "tf"},
		CachePath:        cacheDir,
		CompressMaxSize:  1024 * 1024,
	}

	parse.Handle(state)

	if !state.CacheFs.Updated || state.CacheFs.Fs == nil {
		t.Fatalf("expected full chain to produce CacheFs")
	}

	// Wildcard custom/* must pick up symlinked external mod and override base tf/maps/m.bsp.
	if got := readBzip2(t, state.CacheFs.Fs, "/maps/m.bsp.bz2"); got != "symlink-mod-m" {
		t.Fatalf("got %q, want symlink-mod-m", got)
	}
}
