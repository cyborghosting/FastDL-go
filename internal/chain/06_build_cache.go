package chain

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dsnet/compress/bzip2"
	"github.com/spf13/afero"
)

type CacheFsState struct {
	Updated bool
	Fs      afero.Fs

	cacheState CacheState
}

type BuildCacheFs struct {
	next Handler
}

func (c *BuildCacheFs) Handle(state *State) {
	if c.next != nil {
		defer c.next.Handle(state)
	}

	state.CacheFs.Updated = false

	if !state.OverlayFs.Updated && state.CacheFs.Fs != nil {
		return
	}

	state.CacheFs.Updated = true

	if state.CachePath == "" {
		state.CacheFs.Fs = state.OverlayFs.Fs
		return
	}

	baseFs := state.OverlayFs.Fs
	layerFs := afero.NewBasePathFs(afero.NewOsFs(), state.CachePath)

	cacheFs := newCacheFs(baseFs, layerFs, &state.CacheFs.cacheState, state.CompressMaxSize)

	state.CacheFs.Fs = cacheFs
}

func (c *BuildCacheFs) SetNext(next Handler) {
	c.next = next
}

type cacheFs struct {
	base  afero.Fs
	layer afero.Fs

	cacheState      *CacheState
	compressMaxSize int64
}

type openFunc func(fs afero.Fs, name string) (afero.File, error)

func newCacheFs(base afero.Fs, layer afero.Fs, cacheState *CacheState, compressMaxSize int64) afero.Fs {
	return &cacheFs{base: base, layer: layer, cacheState: cacheState, compressMaxSize: compressMaxSize}
}

func (c *cacheFs) procedure(open openFunc, name string) (afero.File, error) {
	if !strings.HasSuffix(name, ".bz2") {
		return nil, &os.PathError{Op: "open", Path: name, Err: syscall.ENOENT}
	}
	basename := filepath.Clean(strings.TrimSuffix(name, ".bz2"))

	rawFile, err := c.base.Open(basename)
	if err != nil {
		return nil, err
	}
	defer rawFile.Close()

	rawStat, err := rawFile.Stat()
	if err != nil {
		return nil, err
	}
	if !rawStat.Mode().IsRegular() {
		return nil, &os.PathError{Op: "open", Path: name, Err: syscall.ENOENT}
	}

	fp := fileFingerprint(rawStat)
	cacheName := basename + "." + fp + ".bz2"

	compFile, err := open(c.layer, cacheName)
	if err == nil {
		return compFile, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	if rawStat.Size() > c.compressMaxSize {
		return nil, &os.PathError{Op: "open", Path: name, Err: syscall.ENOENT}
	}

	if err := c.cacheState.TryCompress(basename, fp, cacheName, rawFile, c.layer); err != nil {
		return nil, err
	}

	return open(c.layer, cacheName)
}

func (c *cacheFs) Create(name string) (afero.File, error) {
	return nil, syscall.EPERM
}

func (c *cacheFs) Mkdir(name string, perm os.FileMode) error {
	return syscall.EPERM
}

func (c *cacheFs) MkdirAll(path string, perm os.FileMode) error {
	return syscall.EPERM
}

func (c *cacheFs) Open(name string) (afero.File, error) {
	f, err := c.base.Open(name)
	if err == nil {
		return f, nil
	}
	if !errors.Is(err, os.ErrNotExist) || !strings.HasSuffix(name, ".bz2") {
		return nil, err
	}

	open := func(fs afero.Fs, name string) (afero.File, error) {
		return fs.Open(name)
	}

	return c.procedure(open, name)
}

func (c *cacheFs) OpenFile(name string, flag int, perm os.FileMode) (afero.File, error) {
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_APPEND|os.O_CREATE|os.O_TRUNC) != 0 {
		return nil, &os.PathError{Op: "open", Path: name, Err: syscall.EPERM}
	}

	f, err := c.base.OpenFile(name, flag, perm)
	if err == nil {
		return f, nil
	}
	if !errors.Is(err, os.ErrNotExist) || !strings.HasSuffix(name, ".bz2") {
		return nil, err
	}

	open := func(fs afero.Fs, name string) (afero.File, error) {
		return fs.OpenFile(name, flag, perm)
	}

	return c.procedure(open, name)
}

func (c *cacheFs) Remove(name string) error {
	return syscall.EPERM
}

func (c *cacheFs) RemoveAll(p string) error {
	return syscall.EPERM
}

func (c *cacheFs) Rename(o, n string) error {
	return syscall.EPERM
}

func (c *cacheFs) Stat(name string) (os.FileInfo, error) {
	s, err := c.base.Stat(name)
	if err == nil {
		return s, nil
	}
	if !errors.Is(err, os.ErrNotExist) || !strings.HasSuffix(name, ".bz2") {
		return nil, err
	}

	open := func(fs afero.Fs, name string) (afero.File, error) {
		return fs.Open(name)
	}

	f, err := c.procedure(open, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

func (c *cacheFs) Name() string {
	return "CacheFs"
}

func (c *cacheFs) Chmod(name string, mode os.FileMode) error {
	return syscall.EPERM
}

func (c *cacheFs) Chown(name string, uid, gid int) error {
	return syscall.EPERM
}

func (c *cacheFs) Chtimes(name string, atime time.Time, mtime time.Time) error {
	return syscall.EPERM
}

type compressCall struct {
	wg  sync.WaitGroup
	err error
}

type CacheState struct {
	mu       sync.Mutex
	inFlight map[string]*compressCall
	latest   map[string]string
}

func (c *CacheState) TryCompress(basename, fp, cacheName string, r afero.File, fs afero.Fs) error {
	c.mu.Lock()
	if c.inFlight == nil {
		c.inFlight = make(map[string]*compressCall)
	}
	if c.latest == nil {
		c.latest = make(map[string]string)
	}
	c.latest[basename] = fp

	if call, ok := c.inFlight[cacheName]; ok {
		c.mu.Unlock()
		call.wg.Wait()
		return call.err
	}

	call := &compressCall{}
	call.wg.Add(1)
	c.inFlight[cacheName] = call
	c.mu.Unlock()

	var err error
	defer func() {
		c.mu.Lock()
		delete(c.inFlight, cacheName)
		isLatest := c.latest[basename] == fp
		c.mu.Unlock()

		call.err = err
		call.wg.Done()

		if err == nil && isLatest {
			cleanupStaleCache(fs, basename, cacheName)
		}
	}()

	tmp, compressErr := compressFunction(cacheName, r, fs)
	if compressErr != nil {
		err = compressErr
		return err
	}

	if renameErr := rename(fs, tmp, cacheName); renameErr != nil {
		_ = fs.Remove(tmp)
		err = renameErr
		return err
	}

	return nil
}

func cleanupStaleCache(fs afero.Fs, basename, keepCacheName string) {
	dir := filepath.Dir(basename)
	prefix := filepath.Base(basename) + "."
	keep := filepath.Base(keepCacheName)

	entries, err := afero.ReadDir(fs, dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || name == keep {
			continue
		}
		if !isFingerprintCacheName(name, prefix) {
			continue
		}
		_ = fs.Remove(filepath.Join(dir, name))
	}
}

func isFingerprintCacheName(name, prefix string) bool {
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".bz2") {
		return false
	}
	fp := name[len(prefix) : len(name)-len(".bz2")]
	if len(fp) != fingerprintHexLen {
		return false
	}
	for i := 0; i < len(fp); i++ {
		ch := fp[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			return false
		}
	}
	return true
}

func compressFunction(cacheName string, r afero.File, fs afero.Fs) (name string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("compression panic: %v", r)
		}
	}()

	err = fs.MkdirAll(filepath.Dir(cacheName), 0755)
	if err != nil {
		return
	}

	w, err := afero.TempFile(fs, "/", "compress-*.bz2")
	if err != nil {
		return
	}
	name = w.Name()

	err = compressStream(w, r)
	if err != nil {
		w.Close()
		fs.Remove(name)
		return
	}
	w.Close()

	err = fs.Chmod(name, 0644)
	if err != nil {
		fs.Remove(name)
		return
	}

	return
}

func compressStream(w io.Writer, r io.Reader) error {
	b, err := bzip2.NewWriter(w, &bzip2.WriterConfig{Level: bzip2.BestCompression})
	if err != nil {
		return err
	}
	if _, err = io.Copy(b, r); err != nil {
		return err
	}
	return b.Close()
}

func rename(fs afero.Fs, oldname string, newname string) error {
	err := fs.Rename(oldname, newname)
	if err == nil {
		return nil
	}

	if runtime.GOOS != "windows" {
		return err
	}

	err = fs.Remove(newname)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return fs.Rename(oldname, newname)
}
