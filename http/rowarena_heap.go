//go:build !linux && !darwin

package http

import "github.com/logdyhq/logdy-core/models"

// newRowArena falls back to the Go heap where file-backed mappings are not
// portable; the rows are the same, only their pages are not droppable.
func newRowArena(rows int) []models.Row {
	if rows <= 0 {
		return nil
	}
	return make([]models.Row, 0, rows)
}
