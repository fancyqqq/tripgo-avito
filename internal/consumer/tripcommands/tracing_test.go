package tripcommands

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/mock/gomock"

	"github.com/fancyqqq/tripgo-avito/internal/infra/kafka"
	"github.com/fancyqqq/tripgo-avito/internal/model"
)

func TestConsumeContinuesW3CTraceContext(t *testing.T) {
	t.Parallel()
	h, uc, _, metrics := testHandler(t)
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(t.Context()) })
	h.tracer = provider.Tracer("test")
	record, command := sampleCommand(t)
	parent := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1, 2, 3}, SpanID: trace.SpanID{4, 5, 6}, TraceFlags: trace.FlagsSampled})
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(trace.ContextWithSpanContext(t.Context(), parent), carrier)
	for key, value := range carrier {
		record.Headers = append(record.Headers, kafka.Header{Key: key, Value: []byte(value)})
	}
	uc.EXPECT().Execute(gomock.Any(), command).DoAndReturn(func(ctx context.Context, _ model.CreateTripCommand) (bool, error) {
		if trace.SpanContextFromContext(ctx).TraceID() != parent.TraceID() {
			t.Error("trace context lost before usecase")
		}
		return false, nil
	})
	metrics.EXPECT().CommandConsumed(gomock.Any(), "ok")
	if err := h.Handle(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].Name() != "consume" || spans[0].SpanKind() != trace.SpanKindConsumer || spans[0].Parent().SpanID() != parent.SpanID() {
		t.Fatalf("unexpected consumer spans: %+v", spans)
	}
}
