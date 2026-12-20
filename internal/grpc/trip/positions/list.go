package positions

import (
	"context"
	"time"

	"github.com/imrtlDrifter/template/internal/domainerrors"
	tripv1 "github.com/imrtlDrifter/template/internal/generated/trip/v1"
	"github.com/imrtlDrifter/template/internal/grpc/trip/convert"
	"github.com/imrtlDrifter/template/internal/grpc/trip/domainerror"
)

func (h *Handler) ListPositions(ctx context.Context, req *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	id, err := convert.UUID("trip_id", req.GetTripId())
	if err != nil {
		return nil, domainerror.From(err)
	}
	from, to, limit, err := listOptions(req)
	if err != nil {
		return nil, domainerror.From(err)
	}
	positions, err := h.tripService.List(ctx, id)
	if err != nil {
		return nil, domainerror.From(err)
	}

	result := make([]*tripv1.Position, 0, len(positions))
	for _, position := range positions {
		if position.RecordedAt.Before(from) || (!to.IsZero() && position.RecordedAt.After(to)) {
			continue
		}
		result = append(result, convert.Position(position))
		if len(result) == limit {
			break
		}
	}
	return &tripv1.ListPositionsResponse{Positions: result}, nil
}

func listOptions(req *tripv1.ListPositionsRequest) (time.Time, time.Time, int, error) {
	from, err := convert.Time("from", req.GetFrom())
	if err != nil {
		return time.Time{}, time.Time{}, 0, err
	}
	to, err := convert.Time("to", req.GetTo())
	if err != nil {
		return time.Time{}, time.Time{}, 0, err
	}
	if !to.IsZero() && from.After(to) {
		return time.Time{}, time.Time{}, 0, &domainerrors.ValidationError{Field: "to", Message: "must be at or after from"}
	}
	limit := int(req.GetLimit())
	if limit < 0 {
		return time.Time{}, time.Time{}, 0, &domainerrors.ValidationError{Field: "limit", Message: "must not be negative"}
	}
	return from, to, limit, nil
}
