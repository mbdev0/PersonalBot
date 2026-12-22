package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"personal_bot/backend/api/controller"
	"personal_bot/backend/api/dto"
	"personal_bot/backend/internal/core/tasks"
	"personal_bot/backend/internal/core/wallets"
	hubtask "personal_bot/backend/internal/services/subscription_hub/task"
	taskservice "personal_bot/backend/internal/services/task_service"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/gagliardetto/solana-go"
)

type rig struct {
	t        *testing.T
	srv      *httptest.Server
	hub      *hubtask.Hub
	task     tasks.Task
	inflight sync.WaitGroup
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, hub: hubtask.NewTaskSubscriptionHub()}
	svc := taskservice.NewTaskService(nil, r.hub, nil, nil, nil)
	bt := tasks.NewBuyTask(wallets.SolanaWallet{}, solana.PublicKey{}, nil, nil)
	created, err := svc.Create(bt)
	if err != nil {
		t.Fatal(err)
	}
	r.task = created

	mux := NewTaskHandler(controller.NewTaskController(svc, nil, nil, nil))
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.inflight.Add(1)
		defer r.inflight.Done()
		mux.ServeHTTP(w, req)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *rig) dial() *websocket.Conn {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(r.srv.URL, "http")+"/subscribe", &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{"http://localhost:5173"}},
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return c
}

func (r *rig) send(c *websocket.Conn, typ dto.SubType, id int64) {
	if err := wsjson.Write(context.Background(), c, dto.TaskSubscribe{Type: typ, Id: id}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) read(c *websocket.Conn) dto.TaskSubResponse {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var resp dto.TaskSubResponse
	if err := wsjson.Read(ctx, c, &resp); err != nil {
		r.t.Fatalf("expected a message: %v", err)
	}
	return resp
}

// the next message must be the error for an unknown unsubscribe, so any stray event shows up first
func (r *rig) expectSilence(c *websocket.Conn) {
	time.Sleep(150 * time.Millisecond)
	r.send(c, dto.Unsubscribe, 999999)
	if resp := r.read(c); resp.TaskEvent != nil || !strings.Contains(resp.Error, "no active subs") {
		r.t.Fatalf("expected silence then probe error, got %+v", resp)
	}
}

func (r *rig) expectHandlersExit() {
	done := make(chan struct{})
	go func() { r.inflight.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		r.t.Fatal("handler goroutine did not exit after disconnect")
	}
}

func TestSubscribeReceivesAndReplays(t *testing.T) {
	r := newRig(t)
	r.hub.PublishMessage(r.task, "before-subscribe")

	c := r.dial()
	r.send(c, dto.Subscribe, r.task.Id())
	if got := r.read(c); got.TaskEvent == nil || got.TaskEvent.Message != "before-subscribe" {
		t.Fatalf("no replay: %+v", got)
	}

	r.hub.PublishMessage(r.task, "live")
	if got := r.read(c); got.TaskEvent == nil || got.TaskEvent.Message != "live" {
		t.Fatalf("no live event: %+v", got)
	}
	c.Close(websocket.StatusNormalClosure, "")
	r.expectHandlersExit()
}

func TestDuplicateSubscribeRefusedAndNoHang(t *testing.T) {
	r := newRig(t)
	c := r.dial()
	r.send(c, dto.Subscribe, r.task.Id())
	r.send(c, dto.Subscribe, r.task.Id())
	if got := r.read(c); !strings.Contains(got.Error, "already subscribed") {
		t.Fatalf("expected duplicate error, got %+v", got)
	}

	// only one reader: one publish is delivered exactly once
	r.hub.PublishMessage(r.task, "once")
	if got := r.read(c); got.TaskEvent == nil || got.TaskEvent.Message != "once" {
		t.Fatalf("bad event %+v", got)
	}
	r.expectSilence(c)

	c.Close(websocket.StatusNormalClosure, "")
	r.expectHandlersExit() // used to hang in readers.Wait()
}

func TestUnsubscribeStopsEventsAndRejectsRepeat(t *testing.T) {
	r := newRig(t)
	c := r.dial()
	r.send(c, dto.Subscribe, r.task.Id())
	r.hub.PublishMessage(r.task, "a")
	r.read(c)

	r.send(c, dto.Unsubscribe, r.task.Id())
	time.Sleep(100 * time.Millisecond)
	r.hub.PublishMessage(r.task, "after-unsub")
	r.expectSilence(c)

	r.send(c, dto.Unsubscribe, r.task.Id()) // already gone
	if got := r.read(c); !strings.Contains(got.Error, "no active subs") {
		t.Fatalf("expected error, got %+v", got)
	}

	r.send(c, dto.Subscribe, r.task.Id()) // can resubscribe afterwards
	r.hub.PublishMessage(r.task, "again")
	var seen []string
	for range 2 { // replay of last + live may both arrive
		got := r.read(c)
		seen = append(seen, got.TaskEvent.Message)
		if got.TaskEvent.Message == "again" {
			break
		}
	}
	t.Logf("after resubscribe saw %v", seen)
	c.Close(websocket.StatusNormalClosure, "")
	r.expectHandlersExit()
}

func TestTwoConnectionsIndependent(t *testing.T) {
	r := newRig(t)
	a, b := r.dial(), r.dial()
	r.send(a, dto.Subscribe, r.task.Id())
	r.send(b, dto.Subscribe, r.task.Id())
	time.Sleep(150 * time.Millisecond)

	r.hub.PublishMessage(r.task, "both")
	if r.read(a).TaskEvent.Message != "both" || r.read(b).TaskEvent.Message != "both" {
		t.Fatal("fan out failed")
	}

	a.Close(websocket.StatusNormalClosure, "")
	time.Sleep(150 * time.Millisecond)
	r.hub.PublishMessage(r.task, "only-b")
	if got := r.read(b); got.TaskEvent == nil || got.TaskEvent.Message != "only-b" {
		t.Fatalf("b lost events after a left: %+v", got)
	}
	b.Close(websocket.StatusNormalClosure, "")
	r.expectHandlersExit()
}

func TestRemoveClosesStreamButConnectionSurvives(t *testing.T) {
	r := newRig(t)
	c := r.dial()
	r.send(c, dto.Subscribe, r.task.Id())
	time.Sleep(100 * time.Millisecond)

	r.hub.Remove(r.task) // what DeleteTask does
	r.expectSilence(c)   // connection still usable, reader exited quietly

	r.send(c, dto.Unsubscribe, r.task.Id()) // stale unsub must not panic
	time.Sleep(100 * time.Millisecond)
	c.Close(websocket.StatusNormalClosure, "")
	r.expectHandlersExit()
}

func TestSubscribeUnknownTaskAndAbruptDisconnect(t *testing.T) {
	r := newRig(t)
	c := r.dial()
	r.send(c, dto.Subscribe, 424242)
	if got := r.read(c); got.Error == "" {
		t.Fatalf("expected error for unknown task, got %+v", got)
	}
	r.send(c, dto.Subscribe, r.task.Id())
	time.Sleep(100 * time.Millisecond)
	c.CloseNow() // no close frame
	r.expectHandlersExit()
	r.hub.PublishMessage(r.task, "nobody listening") // must not panic or block
}

func TestPublishWhileConnectionsChurn(t *testing.T) {
	r := newRig(t)
	stop := make(chan struct{})
	var pub sync.WaitGroup
	pub.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
				r.hub.PublishMessage(r.task, "x")
				time.Sleep(time.Millisecond)
			}
		}
	})

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			c := r.dial()
			r.send(c, dto.Subscribe, r.task.Id())
			time.Sleep(20 * time.Millisecond)
			c.Close(websocket.StatusNormalClosure, "")
		})
	}
	wg.Wait()
	close(stop)
	pub.Wait()
	r.expectHandlersExit()
}
