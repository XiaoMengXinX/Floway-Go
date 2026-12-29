package platform

import (
	"context"
	"iter"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
)

// BackgroundScheduler runs work that may outlive the request that caused it. The
// process does not exit before the work is done.
type BackgroundScheduler func(work func())

// ChannelCodec converts payloads for transport between processes.
type ChannelCodec[T any] interface {
	Encode(payload T) (string, error)
	Decode(text string) (T, error)
}

// ChannelBroker passes on events by channel. Nothing is kept for channels
// without subscribers.
type ChannelBroker[T any] interface {
	Publish(ctx context.Context, channelID string, payload T) error
	// Subscribe receives everything published after it returns, even if the
	// sequence is consumed later. The subscription lasts until ctx is done, the
	// consumer stops or the channel is closed.
	Subscribe(ctx context.Context, channelID string) iter.Seq2[T, error]
	CloseChannel(ctx context.Context, channelID, reason string) error
}

// Sleep waits for the given time, or returns the abort reason when ctx is done.
func Sleep(ctx context.Context, delay time.Duration) error {
	if ctx.Err() != nil {
		return httpx.AbortReason(ctx)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return httpx.AbortReason(ctx)
	}
}
