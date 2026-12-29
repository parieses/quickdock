//go:build !windows

package speech

import "context"

func playEdgeAudio(_ context.Context, _ string) error { return ErrUnsupported }
