package domainerror

import (
	"errors"

	"github.com/imrtlDrifter/template/internal/domainerrors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type internalError struct {
	cause error
}

func (e internalError) Error() string { return "internal error" }
func (e internalError) Unwrap() error { return e.cause }

func (e internalError) GRPCStatus() *status.Status {
	return status.New(codes.Internal, e.Error())
}

func From(err error) error {
	var validation *domainerrors.ValidationError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &validation):
		return status.Error(codes.InvalidArgument, validation.Error())
	case errors.Is(err, domainerrors.ErrTripNotFound):
		return status.Error(codes.NotFound, domainerrors.ErrTripNotFound.Error())
	case errors.Is(err, domainerrors.ErrTripCompleted):
		return status.Error(codes.FailedPrecondition, domainerrors.ErrTripCompleted.Error())
	case errors.Is(err, domainerrors.ErrDriverBusy):
		return status.Error(codes.AlreadyExists, domainerrors.ErrDriverBusy.Error())
	default:
		return internalError{cause: err}
	}
}
