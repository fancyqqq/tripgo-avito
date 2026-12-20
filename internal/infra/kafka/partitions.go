package kafka

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"
)

type partitionResult struct {
	partition int32
	failed    *kgo.Record
}

type partitionPool struct {
	consumer *Consumer
	finished chan partitionResult
	active   int
}

func newPartitionPool(c *Consumer) *partitionPool {
	return &partitionPool{consumer: c, finished: make(chan partitionResult, c.config.Workers)}
}

func (p *partitionPool) poll(ctx context.Context) kgo.Fetches {
	if p.active == 0 {
		return p.consumer.client.PollRecords(ctx, p.consumer.config.BatchSize)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	fetched := make(chan kgo.Fetches, 1)
	go func() {
		fetched <- p.consumer.client.PollRecords(ctx, p.consumer.config.BatchSize)
	}()
	select {
	case batch := <-fetched:
		return batch
	case result := <-p.finished:
		cancel()
		batch := <-fetched
		p.complete(result)
		return batch
	}
}

func (p *partitionPool) dispatch(workCtx, pollCtx context.Context, fetches kgo.Fetches) {
	fetches.EachPartition(func(partition kgo.FetchTopicPartition) {
		if len(partition.Records) == 0 || pollCtx.Err() != nil {
			return
		}
		if p.active == cap(p.finished) {
			p.complete(<-p.finished)
			if pollCtx.Err() != nil {
				return
			}
		}
		p.consumer.client.PauseFetchPartitions(map[string][]int32{partition.Topic: {partition.Partition}})
		p.active++
		go func() {
			failed := p.consumer.processPartition(workCtx, pollCtx, partition)
			p.finished <- partitionResult{partition: partition.Partition, failed: failed}
		}()
	})
}

func (p *partitionPool) complete(result partitionResult) {
	p.active--
	if r := result.failed; r != nil {
		p.consumer.client.SetOffsets(map[string]map[int32]kgo.EpochOffset{r.Topic: {r.Partition: {Epoch: r.LeaderEpoch, Offset: r.Offset}}})
	}
	p.consumer.client.ResumeFetchPartitions(map[string][]int32{p.consumer.config.Topic: {result.partition}})
}

func (p *partitionPool) collect() {
	for p.active == cap(p.finished) || len(p.finished) > 0 {
		p.complete(<-p.finished)
	}
}

func (p *partitionPool) drain() {
	for p.active > 0 {
		p.complete(<-p.finished)
	}
}

func (c *Consumer) processPartition(workCtx, pollCtx context.Context, partition kgo.FetchTopicPartition) *kgo.Record {
	for _, record := range partition.Records {
		if pollCtx.Err() != nil {
			return nil
		}
		message := Record{Message: Message{
			Topic: record.Topic, Key: record.Key, Value: record.Value,
			Headers: make([]Header, len(record.Headers)),
		}, Partition: record.Partition, Offset: record.Offset}
		for i, header := range record.Headers {
			message.Headers[i] = Header{Key: header.Key, Value: header.Value}
		}
		err := c.handler.Handle(workCtx, message)
		if err == nil {
			ctx, cancel := context.WithTimeout(workCtx, c.config.RequestTimeout)
			err = c.client.CommitRecords(ctx, record)
			cancel()
		}
		if err != nil {
			c.logger.WarnContext(workCtx, "command offset not committed", "topic", record.Topic, "partition", record.Partition, "offset", record.Offset, "error", err)
			return record
		}
	}
	return nil
}
