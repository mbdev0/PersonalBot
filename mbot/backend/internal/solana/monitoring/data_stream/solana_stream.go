package datastream

import (
	"context"
	"errors"
	"personal_bot/backend/internal/solana/monitoring/stream"
	"personal_bot/backend/pkg/logger"
	"sync"
)

type SubFunc func(ctx context.Context, address, wsurl string, output chan<- []byte) error

type SolanaStream struct {
	activeConnections map[string]*connections
	ctx               context.Context
	mu                sync.Mutex
}

func NewSolanaStream(ctx context.Context) *SolanaStream {
	return &SolanaStream{
		activeConnections: map[string]*connections{},
		ctx:               ctx,
	}
}

type connections struct {
	addressConnections map[string]*addressConnection
}

type addressConnection struct {
	stream map[chan []byte]struct{}
	cancel context.CancelFunc
}

func (ss *SolanaStream) SubscribeToTransaction(wsurl, program string) (out <-chan []byte, unsub func(), err error) {
	return ss.subscribeToStream(wsurl, program, stream.StartGeyserTransactionStream)

}

func (ss *SolanaStream) SubscribeToAccountStream(wsurl, account string) (out <-chan []byte, unsub func(), err error) {
	return ss.subscribeToStream(wsurl, account, stream.StartGeyserStreamAccountInfo)
}

func (ss *SolanaStream) subscribeToStream(wsurl, account string, subFunc SubFunc) (out <-chan []byte, unsub func(), err error) {
	ss.mu.Lock()
	defer ss.mu.Unlock()

	solanaConnection, ok := ss.activeConnections[wsurl]
	if !ok {
		solanaConnection = &connections{addressConnections: map[string]*addressConnection{}}
		ss.activeConnections[wsurl] = solanaConnection
	}

	accountConnection, ok := solanaConnection.addressConnections[account]
	if !ok {
		publisherCtx, cancel := context.WithCancel(ss.ctx)
		accountConnection = &addressConnection{stream: map[chan []byte]struct{}{}, cancel: cancel}
		solanaConnection.addressConnections[account] = accountConnection

		publisher := make(chan []byte, 150)
		go func() {
			defer close(publisher)
			if err := subFunc(publisherCtx, account, wsurl, publisher); err != nil && !errors.Is(err, context.Canceled) {
				logger.Error(err)
			}
		}()

		go ss.publish(wsurl, account, accountConnection, publisher)
	}

	outputChan := make(chan []byte, 150)
	accountConnection.stream[outputChan] = struct{}{}

	unsub = func() {
		ss.mu.Lock()
		defer ss.mu.Unlock()

		if _, ok := accountConnection.stream[outputChan]; !ok {
			return
		}
		delete(accountConnection.stream, outputChan)
		close(outputChan)

		// the last subscriber stops the connection
		if len(accountConnection.stream) == 0 {
			accountConnection.cancel()
			ss.remove(wsurl, account, accountConnection)
		}
	}

	return outputChan, unsub, nil
}

func (ss *SolanaStream) publish(wsurl, account string, conn *addressConnection, publisher <-chan []byte) {
	for msg := range publisher {
		ss.mu.Lock()
		for stream := range conn.stream {
			select {
			case stream <- msg:
			default:
			}
		}
		ss.mu.Unlock()
	}

	ss.mu.Lock()
	defer ss.mu.Unlock()

	for stream := range conn.stream {
		close(stream)
	}
	clear(conn.stream)
	conn.cancel()
	ss.remove(wsurl, account, conn)
}

func (ss *SolanaStream) remove(wsurl, account string, conn *addressConnection) {
	solanaConnection, ok := ss.activeConnections[wsurl]
	if !ok || solanaConnection.addressConnections[account] != conn {
		return
	}

	delete(solanaConnection.addressConnections, account)
	if len(solanaConnection.addressConnections) == 0 {
		delete(ss.activeConnections, wsurl)
	}
}
