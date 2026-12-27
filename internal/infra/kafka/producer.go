package kafka

import (
	"context"
	"fmt"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

type Header struct {
	Key   string
	Value []byte
}

type Message struct {
	Topic   string
	Key     []byte
	Value   []byte
	Headers []Header
}

type Producer struct {
	client  client
	timeout time.Duration
}

func NewProducer(brokers []string, timeout time.Duration, options ...kgo.Opt) (*Producer, error) {
	if len(brokers) == 0 {
		return nil, fmt.Errorf("kafka brokers must not be empty")
	}
	if timeout < time.Second {
		return nil, fmt.Errorf("kafka request timeout must be at least 1s")
	}
	options = append([]kgo.Opt{
		kgo.SeedBrokers(brokers...),
		kgo.RequiredAcks(kgo.AllISRAcks()),
		kgo.AllowIdempotentProduceCancellation(),
		kgo.RecordDeliveryTimeout(timeout),
		kgo.ProduceRequestTimeout(timeout),
		kgo.RequestTimeoutOverhead(timeout),
		kgo.DialTimeout(timeout),
	}, options...)
	cl, err := kgo.NewClient(options...)
	if err != nil {
		return nil, fmt.Errorf("init kafka producer: %w", err)
	}
	return &Producer{client: cl, timeout: timeout}, nil
}

func (p *Producer) Publish(ctx context.Context, message Message) error {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	record := &kgo.Record{Topic: message.Topic, Key: message.Key, Value: message.Value, Headers: make([]kgo.RecordHeader, len(message.Headers))}
	for i, header := range message.Headers {
		record.Headers[i] = kgo.RecordHeader{Key: header.Key, Value: header.Value}
	}
	result := make(chan error, 1)
	p.client.TryProduce(ctx, record, func(_ *kgo.Record, err error) { result <- err })
	var err error
	select {
	case err = <-result:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("publish kafka message to %s: %w", message.Topic, err)
	}
	return nil
}

func (p *Producer) Close() {
	p.client.Close()
}
