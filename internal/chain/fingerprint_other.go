//go:build !unix

package chain

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
)

const fingerprintHexLen = 16

func fileFingerprint(s os.FileInfo) string {
	var buf [16]byte
	binary.LittleEndian.PutUint64(buf[0:8], uint64(s.Size()))
	binary.LittleEndian.PutUint64(buf[8:16], uint64(s.ModTime().UnixNano()))
	sum := sha256.Sum256(buf[:])
	return hex.EncodeToString(sum[:fingerprintHexLen/2])
}
