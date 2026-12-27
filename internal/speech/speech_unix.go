//go:build !windows

package speech

import "context"

func Supported() bool { return false }

func ListVoices() ([]Voice, error) { return nil, ErrUnsupported }

func (e *Engine) Speak(_ context.Context, _, _ string, _ int) error {
	return ErrUnsupported
}
