package store

import (
	"fmt"
	"testing"
	"time"

	"github.com/kloudview/kloudview/apps/server/internal/domain"
)

func queueSample(i int) domain.MetricSample {
	return domain.MetricSample{ResourceID: fmt.Sprintf("r-%d", i), Timestamp: time.Unix(int64(i), 0).UTC()}
}

// A save slow enough for the queue to overflow loses its own batch from the
// queue's front. Acknowledging it afterwards must not take the samples now at
// the front, which nobody has written, along with it.
func TestAcknowledgingABatchTheQueueOutranKeepsUnwrittenSamples(t *testing.T) {
	memory := NewMemory()
	for i := 0; i < pendingMetricLimit; i++ {
		memory.AddMetric(queueSample(i))
	}
	batch := memory.pendingMetricBatch()
	if len(batch.samples) != pendingMetricBatchLimit {
		t.Fatalf("batch = %d", len(batch.samples))
	}
	// While the batch is being written, as many arrive again: the batch is
	// pushed out of the queue.
	for i := pendingMetricLimit; i < pendingMetricLimit+pendingMetricBatchLimit; i++ {
		memory.AddMetric(queueSample(i))
	}
	memory.acknowledgeMetricBatch(batch)
	if got := len(memory.pendingMetrics); got != pendingMetricLimit {
		t.Fatalf("queued after acknowledging = %d, want %d: unwritten samples were removed", got, pendingMetricLimit)
	}
	if first := memory.pendingMetrics[0].ResourceID; first != fmt.Sprintf("r-%d", pendingMetricBatchLimit) {
		t.Fatalf("front of the queue = %s", first)
	}
	if memory.DroppedMetrics() != pendingMetricBatchLimit {
		t.Fatalf("dropped = %d", memory.DroppedMetrics())
	}
}

// Half the batch overtaken: the other half is still queued and is what goes.
func TestAcknowledgingAPartlyOvertakenBatchRemovesTheRest(t *testing.T) {
	memory := NewMemory()
	for i := 0; i < pendingMetricLimit; i++ {
		memory.AddMetric(queueSample(i))
	}
	batch := memory.pendingMetricBatch()
	half := pendingMetricBatchLimit / 2
	for i := pendingMetricLimit; i < pendingMetricLimit+half; i++ {
		memory.AddMetric(queueSample(i))
	}
	memory.acknowledgeMetricBatch(batch)
	if got := len(memory.pendingMetrics); got != pendingMetricLimit-half {
		t.Fatalf("queued = %d, want %d", got, pendingMetricLimit-half)
	}
	if first := memory.pendingMetrics[0].ResourceID; first != fmt.Sprintf("r-%d", pendingMetricBatchLimit) {
		t.Fatalf("front of the queue = %s", first)
	}
	// The ordinary case still drains.
	next := memory.pendingMetricBatch()
	memory.acknowledgeMetricBatch(next)
	if got := len(memory.pendingMetrics); got != pendingMetricLimit-half-pendingMetricBatchLimit {
		t.Fatalf("after an ordinary save = %d", got)
	}
}
