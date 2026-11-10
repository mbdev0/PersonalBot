package transaction

import (
	"context"
	"fmt"
	"personal_bot/backend/internal/core/program"
	"personal_bot/backend/internal/core/tasks"
	"personal_bot/backend/internal/services/position"
	subscriptionhub "personal_bot/backend/internal/services/subscription_hub"
	"personal_bot/backend/internal/solana/transaction"
	"time"
)

type Executor struct {
	publisher       subscriptionhub.Publisher
	positionService *position.Service
	steps           Transitions
}

func NewExecutor(publisher subscriptionhub.Publisher, posService *position.Service, steps Transitions) *Executor {
	return &Executor{
		publisher:       publisher,
		positionService: posService,
		steps:           steps,
	}
}

func (e *Executor) GetImplementation(ctx context.Context, task tasks.Task) (transaction.Transaction, error) {
	program := program.Resolve(task.Program())
	switch t := task.(type) {
	case *tasks.BuyTask:
		return program.NewBuyTransaction(t, e.positionService, e.publisher), nil
	case *tasks.SellTask:
		return program.NewSellTransaction(t, e.positionService, e.publisher), nil
	default:
		return nil, fmt.Errorf("unable to find program: %s", task.Program())
	}
}

func (e *Executor) Execute(ctx context.Context, done chan struct{}, tx transaction.Transaction, task tasks.Task) {
	defer close(done)

	retries, delay := retryPolicy(task)

	for {
		state, ok := e.steps[task.State().TaskState]

		// terminal state
		if !ok {
			return
		}

		// if there is ctx error/ cancellation then we set
		if ctx.Err() != nil {
			e.setStateAndPublish(tasks.TaskCancel, task)
			return
		}

		err := state.Fn(ctx, task, tx)

		switch {
		case err == nil:
			e.setStateAndPublish(state.To, task)
		case ctx.Err() != nil:
			e.setStateAndPublish(tasks.TaskCancel, task)
			return
		case retries > 0:
			retries--
			task.Logger().TaskInformation(task.Id(), "retrying...")
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				e.setStateAndPublish(tasks.TaskCancel, task)
				return
			}
		default:
			e.setStateAndPublish(state.OnError, task, err.Error())
			return
		}
	}
}
func (e *Executor) setStateAndPublish(newState tasks.TaskState, t tasks.Task, errMsg ...string) {
	state := tasks.State{TaskState: newState}
	isErr := len(errMsg) > 0 && errMsg[0] != ""
	if isErr {
		t.Logger().TaskError(t.Id(), errMsg[0])
		state.Error = errMsg[0]
		t.SetMessage(errMsg[0])
	} else {
		t.Logger().TaskInformation(t.Id(), fmt.Sprintf("Moving to next state: %s", state.TaskState.ToString()))
	}

	t.SetState(state)
	e.publisher.PublishStateChange(t)
}

func retryPolicy(task tasks.Task) (retries uint16, delay time.Duration) {
	if t, ok := task.(tasks.RetryableTask); ok {
		return t.Retries(), time.Duration(t.RetriesDelayMS()) * time.Millisecond
	}
	return 0, 0
}
