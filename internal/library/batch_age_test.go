package library

import (
	"testing"
	"time"
)

// 慢库上单个批次可能写几十秒，必须按时间兜底提交，否则其他写入等锁超时。
func TestShouldCommitBatchByAge(t *testing.T) {
	now := time.Now()
	if shouldCommitBatch(0, now) {
		t.Fatal("empty fresh batch should not commit")
	}
	if !shouldCommitBatch(1, now.Add(-3*time.Second)) {
		t.Fatal("old batch should commit by age")
	}
	if !shouldCommitBatch(batchSize, now) {
		t.Fatal("full batch should commit")
	}
	if shouldCommitBatch(1, time.Time{}) {
		t.Fatal("zero start should fall back to count only")
	}
}
