package probe

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
)

// 测试进程本身充当假 ffprobe：go test 默认没有 TestMain，这里接管。
// 只有子进程（LIME_FAKE_FFPROBE 非空）走假实现，其余照常跑测试。
// 这样 p.run 的失败路径（超时 / 非零退出 / 输出不可解析 / 空轨道）不用真的 ffprobe 也能测。
func TestMain(m *testing.M) {
	if mode := os.Getenv("LIME_FAKE_FFPROBE"); mode != "" {
		fakeFFprobe(mode)
		return
	}
	os.Exit(m.Run())
}

func fakeFFprobe(mode string) {
	switch mode {
	case "slow":
		time.Sleep(3 * time.Second)
	case "nostreams":
		fmt.Fprint(os.Stdout, `{"streams":[],"format":{"duration":"0.0"}}`)
	case "badjson":
		fmt.Fprint(os.Stdout, `<html>502 Bad Gateway</html>`)
	case "exit":
		fmt.Fprint(os.Stderr, "http://cdn.example/video.mkv: Server returned 403 Forbidden\n")
		os.Exit(1)
	case "errurl":
		fmt.Fprint(os.Stderr, "http://cdn.example/v.mkv?pickcode=SECRET&sha1=abc: Invalid data found when processing input\n")
		os.Exit(1)
	}
	os.Exit(0)
}

func fakeProber(t *testing.T, mode string, timeout time.Duration) *Prober {
	t.Helper()
	t.Setenv("LIME_FAKE_FFPROBE", mode)
	return &Prober{
		bin:     os.Args[0],
		timeout: timeout,
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

// ffprobe 超时：必须尽快返回带 timeout 字样的错误，不能把调用方无限挂住。
func TestRunFFprobeTimeout(t *testing.T) {
	p := fakeProber(t, "slow", 150*time.Millisecond)
	start := time.Now()
	_, err := p.run("http://example.invalid/v.mkv", false)
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("err = %v, want timeout error", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("run took %v, timeout not enforced", took)
	}
}

// 非零退出：错误里保留 ffprobe 的状态说明，但不能把带凭证的 URL 泄漏出去。
func TestRunFFprobeExitErrorsAreRedacted(t *testing.T) {
	p := fakeProber(t, "exit", time.Second)
	_, err := p.run("http://example.invalid/v.mkv", false)
	if err == nil || !strings.Contains(err.Error(), "Server returned 403") {
		t.Fatalf("err = %v, want ffprobe status text", err)
	}
	if strings.Contains(err.Error(), "cdn.example") {
		t.Fatalf("err leaks source URL: %v", err)
	}

	p = fakeProber(t, "errurl", time.Second)
	_, err = p.run("http://example.invalid/v.mkv", false)
	if err == nil {
		t.Fatal("want error for non-zero exit")
	}
	if strings.Contains(err.Error(), "pickcode") || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("err leaks pickcode/sha1: %v", err)
	}
}

// 200 但输出不是 JSON（网关错误页/截断）：返回解码错误。
func TestRunFFprobeBadJSON(t *testing.T) {
	p := fakeProber(t, "badjson", time.Second)
	_, err := p.run("http://example.invalid/v.mkv", false)
	if err == nil || !strings.Contains(err.Error(), "decode ffprobe output") {
		t.Fatalf("err = %v, want decode error", err)
	}
}

// ffprobe 正常返回但没有任何轨道：convert 为空，上层据此标记 failed 而不是写入 0 轨道。
func TestRunFFprobeNoStreams(t *testing.T) {
	p := fakeProber(t, "nostreams", time.Second)
	res, err := p.run("http://example.invalid/v.mkv", false)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if n := len(convert(res)); n != 0 {
		t.Fatalf("convert = %d streams, want 0", n)
	}
}
