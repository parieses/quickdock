//go:build !windows

package speech

import (
	"context"
	"strings"
)

func Supported() bool { return false }

func ListVoices() ([]Voice, error) { return nil, ErrUnsupported }

func (e *Engine) Speak(ctx context.Context, text, voice string, rate int) error {
	if v, ok := strings.CutPrefix(voice, edgeVoicePrefix); ok {
		return e.speakEdgeVoice(ctx, text, v, rate)
	}
	return ErrUnsupported
}
