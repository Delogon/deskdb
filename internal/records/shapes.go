package records

import (
	"time"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
)

// ShapeRecorder is told how long each list query took and which sorts and
// filters it used, so that the index advisor (M7-D02) can see which queries a
// table serves. It never gets a value: the filter's operators and fields are
// all it reads. It must be cheap and must not block.
type ShapeRecorder interface {
	RecordShape(tableID uuid.UUID, sorts []api.Sort, filter *api.Filter, took time.Duration)
}

// SetShapeRecorder wires the recorder of query shapes. It is a setter because
// the advisor is built on tables.
func (s *Service) SetShapeRecorder(r ShapeRecorder) { s.shapes = r }

// recordShape tells the recorder about a first page. Later pages of the same
// query are not counted again.
func (s *Service) recordShape(tableID uuid.UUID, q Query, started time.Time) {
	if s.shapes == nil || q.Cursor != "" || (len(q.Sorts) == 0 && q.Filter == nil) {
		return
	}
	s.shapes.RecordShape(tableID, q.Sorts, q.Filter, time.Since(started))
}
