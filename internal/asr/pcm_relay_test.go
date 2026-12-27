package asr

import (
	"bytes"
	"testing"
)

func TestPCMRelayBufferedThenAttach(t *testing.T) {
	r := NewPCMRelay()
	r.Feed([]byte("a"))
	r.Feed([]byte("b"))
	r.Feed([]byte("c"))

	var got []byte
	r.Attach(func(chunk []byte) { got = append(got, chunk...) })
	if !bytes.Equal(got, []byte("abc")) {
		t.Fatalf("补送顺序错误: got %q", got)
	}
	r.Feed([]byte("d"))
	if !bytes.Equal(got, []byte("abcd")) {
		t.Fatalf("Attach 后未直连转发: got %q", got)
	}
}

func TestPCMRelayDropOldestWhenFull(t *testing.T) {
	r := NewPCMRelay()
	head := bytes.Repeat([]byte{1}, pcmRelayMaxBytes/2+1)
	r.Feed(head)
	r.Feed(bytes.Repeat([]byte{2}, pcmRelayMaxBytes/2+1))
	r.Feed([]byte("tail"))

	var got []byte
	r.Attach(func(chunk []byte) { got = append(got, chunk...) })
	if bytes.HasPrefix(got, head) {
		t.Fatal("超出上限时未丢弃最旧块")
	}
	if !bytes.HasSuffix(got, []byte("tail")) {
		t.Fatal("最新块应被保留")
	}
	if len(got) > pcmRelayMaxBytes {
		t.Fatalf("缓存超出上限: %d", len(got))
	}
}

func TestPCMRelayClear(t *testing.T) {
	r := NewPCMRelay()
	r.Feed([]byte("old"))
	r.Clear()
	var got []byte
	r.Attach(func(chunk []byte) { got = append(got, chunk...) })
	if len(got) != 0 {
		t.Fatalf("Clear 后不应补送旧数据: %q", got)
	}
}
