// Package recovery is the recovery ISO side of VaultForge: the encrypted
// config slot inside the ISO, the console that unlocks it, and restoring a
// server onto an empty disk from its disk image plus newest file backup.
package recovery

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Marker starts the 1 MiB config slot reserved inside the base ISO. The app
// writes the encrypted config right after it, in place, so the ISO never
// needs rebuilding (and stays bootable for BIOS, UEFI and USB).
//
// It is assembled at run time so the agent binary (which is itself inside
// the ISO) never contains the marker as one string: the app must find it
// exactly once.
var Marker = strings.Join([]string{"VAULTFORGE", "RECOVERY", "SLOT", "v1", "7f3a91c2e8d04b6a"}, "-")

// SlotSize is the reserved size, marker included.
const SlotSize = 1 << 20

// header = marker + 4-byte big-endian payload length
var header = len(Marker) + 4

// EmptySlot is the placeholder file baked into the base ISO.
func EmptySlot() []byte {
	b := make([]byte, SlotSize)
	copy(b, Marker)
	return b
}

// ReadSlot returns the payload from a slot file, or nil for an empty slot.
func ReadSlot(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseSlot(b)
}

func parseSlot(b []byte) ([]byte, error) {
	if len(b) < header || string(b[:len(Marker)]) != Marker {
		return nil, errors.New("not a VaultForge recovery slot")
	}
	n := int(binary.BigEndian.Uint32(b[len(Marker):header]))
	if n == 0 {
		return nil, nil
	}
	if header+n > len(b) {
		return nil, errors.New("recovery slot is damaged")
	}
	return b[header : header+n], nil
}

// Patch writes payload into the slot of an ISO file in place. The marker
// must occur exactly once in the file.
func Patch(iso string, payload []byte) error {
	if header+len(payload) > SlotSize {
		return fmt.Errorf("recovery config too large (%d bytes, max %d)", len(payload), SlotSize-header)
	}
	f, err := os.OpenFile(iso, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	offs, err := findAll(f, []byte(Marker))
	if err != nil {
		return err
	}
	if len(offs) != 1 {
		return fmt.Errorf("expected one recovery slot in the ISO, found %d (is this the VaultForge base ISO?)", len(offs))
	}
	slot := make([]byte, SlotSize-len(Marker))
	binary.BigEndian.PutUint32(slot[:4], uint32(len(payload)))
	copy(slot[4:], payload)
	if _, err := f.WriteAt(slot, offs[0]+int64(len(Marker))); err != nil {
		return err
	}
	return f.Sync()
}

// findAll returns every offset of needle in r, reading it once.
func findAll(r io.Reader, needle []byte) ([]int64, error) {
	br := bufio.NewReaderSize(r, 4<<20)
	buf := make([]byte, 4<<20)
	carry := []byte{}
	var base int64 // file offset of carry[0]
	var out []int64
	for {
		n, err := br.Read(buf)
		if n > 0 {
			window := append(carry, buf[:n]...)
			for i := 0; ; {
				j := bytes.Index(window[i:], needle)
				if j < 0 {
					break
				}
				out = append(out, base+int64(i+j))
				i += j + 1
			}
			keep := len(needle) - 1
			if keep > len(window) {
				keep = len(window)
			}
			base += int64(len(window) - keep)
			carry = append([]byte{}, window[len(window)-keep:]...)
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}
