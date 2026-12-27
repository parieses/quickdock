package asr

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newTestEngine 在临时目录伪造资产，使 Ready() 为真，无需真实模型即可测队列调度。
func newTestEngine(t *testing.T) *Engine {
	t.Helper()
	base := t.TempDir()
	e := New(base)
	for _, p := range []string{e.ExePath(), e.ModelPath(), e.TokensPath()} {
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("stub"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func waitBatchTerminal(t *testing.T, m *BatchManager, timeout time.Duration) []BatchJob {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		jobs := m.List()
		all := true
		for _, j := range jobs {
			if !isTerminal(j.Status) {
				all = false
				break
			}
		}
		if all && len(jobs) > 0 {
			return jobs
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("batch did not finish in %s: %+v", timeout, m.List())
	return nil
}

func TestBatchEnqueueWritesTxtAndDeduplicates(t *testing.T) {
	e := newTestEngine(t)
	m := NewBatchManager(e)
	m.SetTranscriber(func(_ context.Context, src string) (string, error) {
		return "<|zh|>你好 " + filepath.Base(src), nil
	})
	var snapshots int
	m.SetUpdateCallback(func(_ []BatchJob) { snapshots++ })

	dir := t.TempDir()
	first := filepath.Join(dir, "a.wav")
	second := filepath.Join(dir, "b.wav")
	for _, p := range []string{first, second} {
		if err := os.WriteFile(p, []byte("RIFF"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	paths, _ := json.Marshal([]string{first, second, first})
	added, _, err := m.Enqueue(string(paths), "")
	if err != nil {
		t.Fatal(err)
	}
	if added != 2 {
		t.Fatalf("added = %d, want 2", added)
	}
	jobs := waitBatchTerminal(t, m, 3*time.Second)
	if len(jobs) != 2 {
		t.Fatalf("jobs = %d, want 2", len(jobs))
	}
	for _, j := range jobs {
		if j.Status != batchStatusDone {
			t.Fatalf("%s status = %s, err = %s", j.Name, j.Status, j.Error)
		}
		data, err := os.ReadFile(j.Target)
		if err != nil {
			t.Fatal(err)
		}
		want := "你好 " + j.Name + "\n"
		if string(data) != want {
			t.Fatalf("%s content = %q, want %q", j.Target, string(data), want)
		}
		if strings.Contains(string(data), "<|zh|>") {
			t.Fatal("SenseVoice tags were not cleaned")
		}
	}
	if snapshots < 2 {
		t.Fatalf("snapshots = %d, want at least 2", snapshots)
	}
}

func TestBatchTargetCollisionAvoidsOverwrite(t *testing.T) {
	e := newTestEngine(t)
	m := NewBatchManager(e)
	dir := t.TempDir()
	out := t.TempDir()
	existing := filepath.Join(out, "rec.txt")
	if err := os.WriteFile(existing, []byte("keep me"), 0644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "rec.wav")
	if err := os.WriteFile(src, []byte("RIFF"), 0644); err != nil {
		t.Fatal(err)
	}
	paths, _ := json.Marshal([]string{src})
	if _, _, err := m.Enqueue(string(paths), out); err != nil {
		t.Fatal(err)
	}
	target, ok := m.TargetOf(m.List()[0].ID)
	if !ok || target == existing {
		t.Fatalf("target = %q, want a non-colliding path", target)
	}
	if filepath.Dir(target) != filepath.Clean(out) || !strings.HasPrefix(filepath.Base(target), "rec") {
		t.Fatalf("target = %q, out = %q, dir = %q", target, out, filepath.Dir(target))
	}
}

func TestBatchCancelRunningAndQueued(t *testing.T) {
	e := newTestEngine(t)
	m := NewBatchManager(e)
	started := make(chan struct{}, 1)
	m.SetTranscriber(func(ctx context.Context, _ string) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	})
	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"a.wav", "b.wav"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("RIFF"), 0644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	raw, _ := json.Marshal(paths)
	if _, _, err := m.Enqueue(string(raw), ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker never started")
	}
	ids := []string{}
	for _, j := range m.List() {
		ids = append(ids, j.ID)
	}
	if n := m.Cancel(ids); n != 2 {
		t.Fatalf("Cancel = %d, want 2", n)
	}
	jobs := waitBatchTerminal(t, m, 3*time.Second)
	for _, j := range jobs {
		if j.Status != batchStatusCancelled {
			t.Fatalf("%s status = %s, want cancelled", j.Name, j.Status)
		}
	}
	if n := m.Clear(); n != 2 || len(m.List()) != 0 {
		t.Fatalf("Clear = %d, remaining = %d", n, len(m.List()))
	}
}

func TestSupportedAudioExt(t *testing.T) {
	for _, ext := range []string{".wav", ".MP3", ".m4a", ".flac", ".ogg", ".opus", ".wma", ".webm", ".mp4", ".mkv"} {
		if !SupportedAudioExt(ext) {
			t.Fatalf("SupportedAudioExt(%q) = false", ext)
		}
	}
	for _, ext := range []string{".txt", ".exe", ".pdf", ""} {
		if SupportedAudioExt(ext) {
			t.Fatalf("SupportedAudioExt(%q) = true", ext)
		}
	}
}
