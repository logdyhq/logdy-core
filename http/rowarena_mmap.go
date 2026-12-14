//go:build linux || darwin

package http

import (
	"os"
	"syscall"
	"unsafe"

	"github.com/logdyhq/logdy-core/models"
)

// newRowArena reserves the ring's row storage in a file-backed mapping: the
// rows are pointer-free, so the GC never scans them and the kernel can drop
// cold pages under memory pressure — the buffer keeps only its hot window
// resident. The temp file is unlinked immediately; the mapping stays.
func newRowArena(rows int) []models.Row {
	if rows <= 0 {
		return nil
	}
	size := rows * int(unsafe.Sizeof(models.Row{}))

	f, err := os.CreateTemp("", "logdy-rows-*")
	if err != nil {
		return nil
	}
	defer os.Remove(f.Name()) // the mapping outlives the name
	if err := f.Truncate(int64(size)); err != nil {
		f.Close()
		return nil
	}

	mapped, err := syscall.Mmap(int(f.Fd()), 0, size, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	f.Close()
	if err != nil || len(mapped) == 0 {
		return nil
	}

	rowsView := unsafe.Slice((*models.Row)(unsafe.Pointer(&mapped[0])), rows)
	return rowsView[:0:rows]
}
