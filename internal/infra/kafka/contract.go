package kafka

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"
)

//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}
type (
	writer interface {
		Write(ctx context.Context, record *kgo.Record) error
	}

	eventLogger interface {
		ErrorContext(ctx context.Context, err error, msg string, extra ...any)
	}
)
