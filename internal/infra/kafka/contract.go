package kafka

import (
	"context"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

type client interface {
	TryProduce(context.Context, *kgo.Record, func(*kgo.Record, error))
	Close()
}

type consumerClient interface {
	PollRecords(context.Context, int) kgo.Fetches
	PauseFetchPartitions(map[string][]int32) map[string][]int32
	ResumeFetchPartitions(map[string][]int32)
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
