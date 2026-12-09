package kafka

import (
	"context"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

type client interface {
	ProduceSync(context.Context, ...*kgo.Record) kgo.ProduceResults
	Close()
}

type consumerClient interface {
	PollRecords(context.Context, int) kgo.Fetches
	CommitRecords(context.Context, ...*kgo.Record) error
	SetOffsets(map[string]map[int32]kgo.EpochOffset)
	AllowRebalance()
	LeaveGroupContext(context.Context) error
	Close()
}

type commandHandler interface {
	Handle(context.Context, Record) error
}

type lagReader interface {
	Lag(context.Context, ...string) (kadm.DescribedGroupLags, error)
}

type lagMetrics interface {
	ConsumerLag(context.Context, int64)
}
