package api

import (
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestIDBatchQueueCoalescesAndDeduplicates(t *testing.T) {
	var (
		mu   sync.Mutex
		got  [][]string
		done = make(chan struct{}, 2)
		q    *idBatchQueue
		runs int
	)
	q = newIDBatchQueue(20*time.Millisecond, func(ids []string) {
		mu.Lock()
		got = append(got, append([]string(nil), ids...))
		runs++
		first := runs == 1
		mu.Unlock()
		done <- struct{}{}
		if first {
			// 第一轮处理期间继续投递，应合并到下一轮。
			q.Enqueue([]string{"c", "a"})
		}
	})
	q.Enqueue([]string{"b", "a", "a"})
	q.Enqueue([]string{"a", "c"})

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("first batch did not run")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("second batch did not run")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("batches = %v, want 2", got)
	}
	if !reflect.DeepEqual(got[0], []string{"a", "b", "c"}) {
		t.Fatalf("first batch = %v, want sorted dedup [a b c]", got[0])
	}
	if !reflect.DeepEqual(got[1], []string{"a", "c"}) {
		t.Fatalf("second batch = %v, want [a c]", got[1])
	}
}
