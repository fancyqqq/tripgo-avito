package positions

import (
	"context"
	"runtime/debug"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	resultSuccess = "success"
	resultError   = "error"
)

func (p *Pool) work(ctx context.Context) {
	defer p.wg.Done()
	for {
		queued := p.take(ctx)
		if queued == nil {
			return
		}
		p.process(ctx, queued)
	}
}

func (p *Pool) take(ctx context.Context) *task {
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.queue.len() == 0 && !p.closed && ctx.Err() == nil {
		p.ready.Wait()
	}
	if ctx.Err() != nil || p.queue.len() == 0 {
		return nil
	}
	p.active++
	return p.queue.popOldest()
}

func (p *Pool) process(ctx context.Context, queued *task) {
	options := []trace.SpanStartOption{trace.WithNewRoot(), trace.WithAttributes(attribute.String("trip_id", queued.trip.TripID.String()))}
	if queued.origin.IsValid() {
		options = append(options, trace.WithLinks(trace.Link{SpanContext: queued.origin}))
	}
	ctx, span := p.tracer.Start(ctx, "positions.request", options...)
	defer span.End()
	started := time.Now()
	result := resultSuccess
	defer func() {
		if recovered := recover(); recovered != nil {
			result = resultError
			span.SetStatus(codes.Error, "position request panicked")
			p.logger.ErrorContext(ctx, "position request panicked", "trip_id", queued.trip.TripID, "panic", recovered, "stack", string(debug.Stack()))
		}
		p.complete(queued)
		span.SetAttributes(attribute.String("result", result))
		p.metrics.RequestFinished(ctx, result, time.Since(started))
	}()
	requestCtx, cancel := context.WithTimeout(ctx, p.config.RequestTimeout)
	defer cancel()
	if err := p.gateway.RequestPosition(requestCtx, queued.trip.TripID, queued.trip.DriverID); err != nil {
		result = resultError
		span.RecordError(err)
		span.SetStatus(codes.Error, "position request failed")
		p.logger.WarnContext(ctx, "position request failed", "trip_id", queued.trip.TripID, "error", err)
	}
}

func (p *Pool) complete(queued *task) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.pending, queued.trip.TripID)
	p.active--
}
