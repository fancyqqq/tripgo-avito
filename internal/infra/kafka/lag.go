package kafka

import (
	"context"
	"fmt"
	"time"
)

func (c *Consumer) sampleLag(ctx context.Context) {
	ticker := time.NewTicker(c.config.LagInterval)
	defer ticker.Stop()
	for {
		if err := c.measureLag(ctx); err != nil && ctx.Err() == nil {
			c.logger.WarnContext(ctx, "consumer lag unavailable", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Consumer) measureLag(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, c.config.RequestTimeout)
	defer cancel()
	groups, err := c.admin.Lag(ctx, c.config.Group)
	if err != nil {
		return fmt.Errorf("fetch group lag: %w", err)
	}
	group, ok := groups[c.config.Group]
	if !ok {
		return fmt.Errorf("consumer group lag missing")
	}
	if err := group.Error(); err != nil {
		return fmt.Errorf("read group lag: %w", err)
	}
	var lag int64
	for _, partition := range group.Lag[c.config.Topic] {
		if partition.Err != nil {
			return fmt.Errorf("read partition lag: %w", partition.Err)
		}
		lag += max(partition.Lag, 0)
	}
	c.metrics.ConsumerLag(ctx, lag)
	return nil
}
