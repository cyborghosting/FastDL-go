//go:build unix

package chain

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"syscall"
)

const fingerprintHexLen = 16

func fileFingerprint(s os.FileInfo) string {
	var buf [32]byte
	binary.LittleEndian.PutUint64(buf[0:8], uint64(s.Size()))
	binary.LittleEndian.PutUint64(buf[8:16], uint64(s.ModTime().UnixNano()))
	if st, ok := s.Sys().(*syscall.Stat_t); ok {
		binary.LittleEndian.PutUint64(buf[16:24], uint64(st.Dev))
		binary.LittleEndian.PutUint64(buf[24:32], uint64(st.Ino))
	}
	sum := sha256.Sum256(buf[:])
	return hex.EncodeToString(sum[:fingerprintHexLen/2])
}
