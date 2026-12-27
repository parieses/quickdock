package asr

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestWavPCM(t *testing.T) {
	pcm := []byte{1, 2, 3, 4, 5, 6}
	wav := make([]byte, 44+len(pcm))
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(len(wav)-8))
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)
	binary.LittleEndian.PutUint16(wav[20:22], 1)
	binary.LittleEndian.PutUint16(wav[22:24], 1)
	binary.LittleEndian.PutUint32(wav[24:28], captureSampleRate)
	binary.LittleEndian.PutUint32(wav[28:32], captureSampleRate*2)
	binary.LittleEndian.PutUint16(wav[32:34], 2)
	binary.LittleEndian.PutUint16(wav[34:36], 16)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], uint32(len(pcm)))
	copy(wav[44:], pcm)

	got, err := wavPCM(wav)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, pcm) {
		t.Fatalf("PCM = %v, want %v", got, pcm)
	}
	if _, err := wavPCM([]byte("not a wav")); err == nil {
		t.Fatal("invalid header should fail")
	}
}
