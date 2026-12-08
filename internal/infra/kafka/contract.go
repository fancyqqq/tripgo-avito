package kafka

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"
)

type client interface {
	ProduceSync(context.Context, ...*kgo.Record) kgo.ProduceResults
	Close()
}
