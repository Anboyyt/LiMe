package library

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"lime/internal/nfo"
	"lime/internal/strm"
)

func TestFailureTrackerAggregates(t *testing.T) {
	tr := newFailureTracker()
	for i := 0; i < 5; i++ {
		_, logNow := tr.note(failDBWrite, fmt.Sprintf("/a/%d.strm", i), errors.New("disk I/O error"))
		// 前 3 条逐条打，之后等到 1000 条再打。
		if want := i < maxFailureSamples; logNow != want {
			t.Fatalf("note #%d logNow=%v want %v", i+1, logNow, want)
		}
	}
	// 同一类别 + 同一路径只算一次，避免一个目录里的多个版本重复计数。
	before, _ := tr.note(failDBWrite, "/a/0.strm", errors.New("disk I/O error"))
	if before != 5 {
		t.Fatalf("dedupe changed count: %d", before)
	}

	reasons := tr.snapshot(10)
	if len(reasons) != 1 {
		t.Fatalf("reasons = %+v", reasons)
	}
	if reasons[0].Category != failDBWrite || reasons[0].Count != 5 {
		t.Fatalf("reason = %+v", reasons[0])
	}
	if reasons[0].SamplePath == "" || reasons[0].SampleErr == "" {
		t.Fatalf("sample missing: %+v", reasons[0])
	}
	if got := tr.summary(6); got != "db_write=5" {
		t.Fatalf("summary = %q", got)
	}
}

func TestFailureTrackerRateLimitAndOrder(t *testing.T) {
	tr := newFailureTracker()
	for i := 0; i < 1200; i++ {
		tr.note(failNFOXML, fmt.Sprintf("/x/%d.nfo", i), errors.New("xml: unexpected EOF"))
	}
	logs := 0
	for i := 0; i < 1200; i++ {
		if _, logNow := tr.note(failNFOXML, fmt.Sprintf("/x/%d.nfo", i), errors.New("xml: unexpected EOF")); logNow {
			logs++
		}
	}
	// 第二轮全部命中去重，不应该再打日志。
	if logs != 0 {
		t.Fatalf("deduped notes logged %d times", logs)
	}
	if got := tr.countPrefix("nfo_"); got != 1200 {
		t.Fatalf("nfo count = %d", got)
	}
}

func TestClassifyErrors(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{strm.ErrEmpty, failStrmEmpty},
		{&fs.PathError{Op: "open", Path: "/x", Err: fs.ErrNotExist}, failStrmMissing},
		{&fs.PathError{Op: "open", Path: "/x", Err: fs.ErrPermission}, failStrmPermission},
		{errors.New("read tcp: i/o timeout"), failStrmRead},
	}
	for _, c := range cases {
		if got := classifyStrmErr(c.err); got != c.want {
			t.Fatalf("classify %v = %q, want %q", c.err, got, c.want)
		}
	}

	nfoCases := []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w: /x.nfo", nfo.ErrEncoding), failNFOEncoding},
		{&fs.PathError{Op: "open", Path: "/x.nfo", Err: fs.ErrPermission}, failNFORead},
		{errors.New("parse /x.nfo: unexpected EOF"), failNFOXML},
	}
	for _, c := range nfoCases {
		if got := classifyNFOErr(c.err); got != c.want {
			t.Fatalf("classify nfo %v = %q, want %q", c.err, got, c.want)
		}
	}
}

// 扫描结束后，坏的本地 NFO 必须出现在 FailedReasons 里，
// 而且默认 INFO 级别下的汇总日志也能拿到同一份数据（Status 已持久化）。
func TestScanRecordsLocalMetaFailures(t *testing.T) {
	root := t.TempDir()
	badDir := filepath.Join(root, "电影")
	writeStrm(t, filepath.Join(badDir, "bad.strm"), "http://host/1?drive_id=6&file_id=bad&size=100&file_name=bad.mp4")
	// GBK 字节：不是合法 UTF-8。
	if err := os.WriteFile(filepath.Join(badDir, "bad.nfo"), []byte{0xC4, 0xE3, 0xBA, 0xC3}, 0o644); err != nil {
		t.Fatal(err)
	}
	goodDir := filepath.Join(root, "电影2")
	writeStrm(t, filepath.Join(goodDir, "good.strm"), "http://host/2?drive_id=6&file_id=good&size=100&file_name=good.mp4")
	if err := os.WriteFile(filepath.Join(goodDir, "good.nfo"), []byte("<movie><title>好片</title></movie>"), 0o644); err != nil {
		t.Fatal(err)
	}

	sc := newProgressScanner(t, root)
	if _, err := sc.ScanAll(); err != nil {
		t.Fatal(err)
	}

	st := sc.Status()
	var enc *FailureReason
	for i := range st.FailedReasons {
		if st.FailedReasons[i].Category == failNFOEncoding {
			enc = &st.FailedReasons[i]
		}
	}
	if enc == nil || enc.Count == 0 {
		t.Fatalf("missing nfo_encoding reason: %+v", st.FailedReasons)
	}
	if enc.SamplePath == "" || enc.SampleErr == "" {
		t.Fatalf("reason without sample: %+v", enc)
	}
	if st.NFOApplied != 1 {
		t.Fatalf("nfo applied = %d, want 1", st.NFOApplied)
	}

	// 重启后（重新 New）仍能恢复上一轮的失败汇总。
	sc2 := New(sc.db, sc.log)
	if got := sc2.Status().FailedReasons; len(got) == 0 {
		t.Fatalf("reasons not persisted: %+v", got)
	}
}

func TestFailureTrackerSummaryEmpty(t *testing.T) {
	if got := newFailureTracker().summary(6); got != "" {
		t.Fatalf("summary = %q", got)
	}
	if got := newFailureTracker().snapshot(10); len(got) != 0 {
		t.Fatalf("snapshot = %+v", got)
	}
}
