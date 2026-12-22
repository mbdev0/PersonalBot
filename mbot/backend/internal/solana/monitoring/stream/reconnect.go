package stream

import (
	"context"
	"personal_bot/backend/pkg/logger"
	"time"
)

const (
	reconnectMinDelay = time.Second
	reconnectMaxDelay = 30 * time.Second
	// a connection that lasted this long is considered healthy, so the delay starts over
	healthyAfter = time.Minute
)

// reconnect keeps calling run until ctx is cancelled, waiting longer between attempts the more
// often run fails quickly. It only returns once ctx is done.
func reconnect(ctx context.Context, name string, run func() error) error {
	delay := reconnectMinDelay

	for {
		started := time.Now()
		err := run()

		if ctx.Err() != nil {
			return ctx.Err()
		}

		if time.Since(started) > healthyAfter {
			delay = reconnectMinDelay
		}
		logger.Error(name+" stream dropped, reconnecting in "+delay.String()+": ", err)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}

		delay = min(delay*2, reconnectMaxDelay)
	}
}
