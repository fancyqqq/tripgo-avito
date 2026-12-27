package positions

import "container/heap"

const (
	oldest = iota
	newest
)

// Both heaps reference the same tasks. Their indices let us remove a task
// from either end or cancel it by ID in O(log n) under the pool mutex.
type priorityQueue struct {
	first    taskHeap
	last     taskHeap
	sequence uint64
}

func newPriorityQueue() priorityQueue {
	return priorityQueue{first: taskHeap{order: oldest}, last: taskHeap{order: newest}}
}

func (q *priorityQueue) len() int {
	return q.first.Len()
}

func (q *priorityQueue) newest() *task {
	return q.last.items[0]
}

func (q *priorityQueue) popOldest() *task {
	t := q.first.items[0]
	q.remove(t)
	return t
}

func (q *priorityQueue) push(t *task) {
	q.sequence++
	t.sequence = q.sequence
	heap.Push(&q.first, t)
	heap.Push(&q.last, t)
}

func (q *priorityQueue) remove(t *task) {
	heap.Remove(&q.first, t.index[oldest])
	heap.Remove(&q.last, t.index[newest])
}

type taskHeap struct {
	order int
	items []*task
}

func (h taskHeap) Len() int { return len(h.items) }

func (h taskHeap) Less(i, j int) bool {
	a, b := h.items[i], h.items[j]
	if h.order == newest {
		a, b = b, a
	}
	if a.trip.LastActivityAt.Equal(b.trip.LastActivityAt) {
		return a.sequence < b.sequence
	}
	return a.trip.LastActivityAt.Before(b.trip.LastActivityAt)
}

func (h taskHeap) Swap(i, j int) {
	h.items[i], h.items[j] = h.items[j], h.items[i]
	h.items[i].index[h.order] = i
	h.items[j].index[h.order] = j
}

func (h *taskHeap) Push(value any) {
	t := value.(*task)
	t.index[h.order] = len(h.items)
	h.items = append(h.items, t)
}

func (h *taskHeap) Pop() any {
	i := len(h.items) - 1
	t := h.items[i]
	h.items[i] = nil
	h.items = h.items[:i]
	t.index[h.order] = -1
	return t
}
