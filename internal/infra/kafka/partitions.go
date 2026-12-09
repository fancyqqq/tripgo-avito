package kafka

import (
	"context"
	"sync"

	"github.com/twmb/franz-go/pkg/kgo"
)

func (c *Consumer) processBatch(workCtx, pollCtx context.Context, fetches kgo.Fetches) {
	var partitions []kgo.FetchTopicPartition
	fetches.EachPartition(func(partition kgo.FetchTopicPartition) {
		if len(partition.Records) > 0 {
			partitions = append(partitions, partition)
		}
	})
	jobs := make(chan kgo.FetchTopicPartition)
	var joined sync.WaitGroup
	for range min(c.config.Workers, len(partitions)) {
		joined.Go(func() {
			for partition := range jobs {
				c.processPartition(workCtx, pollCtx, partition)
			}
		})
	}
	for _, partition := range partitions {
		select {
		case jobs <- partition:
		case <-pollCtx.Done():
		}
	}
	close(jobs)
	joined.Wait()
}

func (c *Consumer) processPartition(workCtx, pollCtx context.Context, partition kgo.FetchTopicPartition) {
	for _, record := range partition.Records {
		if pollCtx.Err() != nil {
			return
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
			c.client.SetOffsets(map[string]map[int32]kgo.EpochOffset{record.Topic: {record.Partition: {Epoch: record.LeaderEpoch, Offset: record.Offset}}})
			return
		}
	}
}
