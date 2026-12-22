package stream

import (
	"context"
	"personal_bot/backend/internal/core/constants"
	"personal_bot/backend/pkg/logger"
	"time"

	"github.com/avast/retry-go/v4"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// StartGeyserStreamAccountInfo streams the account and reconnects whenever the connection drops,
// it only returns once ctx is cancelled
func StartGeyserStreamAccountInfo(ctx context.Context, address, wsUrl string, accountinfoChan chan<- []byte) error {
	return reconnect(ctx, "account", func() error {
		return GeyserStreamAccountInfo(ctx, address, wsUrl, accountinfoChan)
	})
}

func GeyserStreamAccountInfo(ctx context.Context, address, wsUrl string, accountinfoChan chan<- []byte) error {
	// stops the ping goroutine once this connection is done
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	ws, err := retry.DoWithData(
		func() (*websocket.Conn, error) {
			ws, _, err := websocket.Dial(ctx, wsUrl, nil)
			if err != nil {
				return nil, err
			}
			return ws, nil
		}, retry.Attempts(constants.Retries))

	if err != nil {
		return err
	}

	defer func(ws *websocket.Conn, code websocket.StatusCode, reason string) {
		err := ws.Close(code, reason)
		if err != nil {
			logger.Error(err.Error())
		}
	}(ws, websocket.StatusNormalClosure, "websocket closed")

	ws.SetReadLimit(constants.WebSocketReadLimit)

	err = wsjson.Write(ctx, ws, map[string]any{
		"jsonrpc": "2.0",
		"id":      420,
		"method":  "accountSubscribe",
		"params": []any{
			address,
			map[string]any{
				"commitment": "processed",
				"encoding":   "base64",
			},
		},
	})

	if err != nil {
		return err
	}

	var firstMessage any
	err = wsjson.Read(ctx, ws, &firstMessage)
	if err != nil {
		return err
	}

	ticker := time.NewTicker(10 * time.Second)
	go func(ctx context.Context) {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				ws.Ping(ctx)
			}
		}
	}(ctx)

	for {
		_, raw, err := ws.Read(ctx)
		if err != nil {
			logger.Error("Error reading from websocket", err)
			return err
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case accountinfoChan <- raw:
		}
	}
}
