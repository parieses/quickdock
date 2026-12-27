package asr

import (
	"encoding/binary"
	"math"
	"testing"
	"time"
)

func TestStreamTextState(t *testing.T) {
	var st streamTextState
	steps := []struct {
		r    streamResult
		want string
	}{
		{streamResult{Text: "今天", Segment: 0}, "今天"},
		{streamResult{Text: "今天天气", Segment: 0}, "今天天气"}, // partial 替换而非追加
		{streamResult{Text: "今天天气不错", Segment: 0, IsFinal: true}, "今天天气不错"},
		{streamResult{Text: "明天", Segment: 1}, "今天天气不错明天"},
		{streamResult{Text: "明天见", Segment: 1, IsEOF: true, IsFinal: true}, "今天天气不错明天见"},
		{streamResult{Text: "过期结果", Segment: 0}, "今天天气不错明天见"}, // 旧 segment 忽略
	}
	for i, step := range steps {
		if got := st.apply(step.r); got != step.want {
			t.Fatalf("step %d: got %q, want %q", i, got, step.want)
		}
	}
}

func TestStreamTextStateEmptyFinal(t *testing.T) {
	var st streamTextState
	st.apply(streamResult{Text: "", Segment: 0, IsFinal: true})
	st.apply(streamResult{Text: "你好", Segment: 1})
	if got := st.text(); got != "你好" {
		t.Fatalf("got %q", got)
	}
}

func TestPCMToFloat32LE(t *testing.T) {
	pcm := make([]byte, 6)
	zero, pos, neg := int16(0), int16(16384), int16(-16384)
	binary.LittleEndian.PutUint16(pcm[0:2], uint16(zero))
	binary.LittleEndian.PutUint16(pcm[2:4], uint16(pos))
	binary.LittleEndian.PutUint16(pcm[4:6], uint16(neg))
	out := pcmToFloat32LE(pcm)
	if len(out) != 12 {
		t.Fatalf("len = %d", len(out))
	}
	want := []float32{0, 0.5, -0.5}
	for i, w := range want {
		got := math.Float32frombits(binary.LittleEndian.Uint32(out[i*4 : i*4+4]))
		if got != w {
			t.Fatalf("sample %d: got %v, want %v", i, got, w)
		}
	}
}

func TestStreamSendWait(t *testing.T) {
	now := time.Now()
	last := now.Add(-20 * time.Millisecond)
	if got := streamSendWait(last, 0, now); got < 70*time.Millisecond || got > 90*time.Millisecond {
		t.Fatalf("稳态应等待约 80ms, got %v", got)
	}
	if got := streamSendWait(last, streamMaxPendingFrames+1, now); got != 0 {
		t.Fatalf("积压时应立即发送, got %v", got)
	}
	if got := streamSendWait(now.Add(-200*time.Millisecond), 0, now); got != 0 {
		t.Fatalf("已超时无需等待, got %v", got)
	}
}

func TestStreamModelPaths(t *testing.T) {
	e := New(t.TempDir())
	if e.StreamModelReady() {
		t.Fatal("fresh engine should not have stream model")
	}
	if e.StreamModelDir() == e.ModelDir() {
		t.Fatal("stream model dir must not overlap SenseVoice model dir")
	}
	if err := e.DeleteStreamModel(); err != nil {
		t.Fatal(err)
	}
}
