package task

import (
	"personal_bot/backend/internal/core/tasks"
	subscriptionhub "personal_bot/backend/internal/services/subscription_hub"
	"time"
)

type Hub struct {
	subhub *subscriptionhub.Hub[int64, tasks.TaskEvent]
}

func NewTaskSubscriptionHub() *Hub {
	return &Hub{
		subhub: subscriptionhub.NewSubHub[int64, tasks.TaskEvent](),
	}
}

func (h *Hub) Subscribe(task tasks.Task) (<-chan tasks.TaskEvent, func()) {
	sub, unsub := h.subhub.Subscribe(task.Id())
	return sub.C, unsub
}

// Remove closes every subscription to the task, call it when the task is deleted
func (h *Hub) Remove(task tasks.Task) {
	h.subhub.Remove(task.Id())
}

func (h *Hub) publish(task tasks.Task, event tasks.TaskEvent) {
	h.subhub.Publish(task.Id(), event)
}

func (h *Hub) PublishStateChange(task tasks.Task) {

	wsState := tasks.StateDto{
		TaskState: task.State().TaskState.ToString(),
		Error:     task.State().Error,
	}

	taskEvent := tasks.TaskEvent{
		TaskId:    task.Id(),
		State:     wsState,
		Time:      time.Now().Local().String(),
		EventType: tasks.StateUpdate,
	}

	if task.GetStrategyId() != nil {
		taskEvent.StrategyId = *task.GetStrategyId()
	}

	h.publish(task, taskEvent)
}

func (h *Hub) PublishMessage(task tasks.Task, message string) {
	wsState := tasks.StateDto{
		TaskState: task.State().TaskState.ToString(),
		Error:     task.State().Error,
	}

	taskEvent := tasks.TaskEvent{
		TaskId:    task.Id(),
		State:     wsState,
		Time:      time.Now().Local().String(),
		Message:   message,
		EventType: tasks.ProgressMessage,
	}

	if task.GetStrategyId() != nil {
		taskEvent.StrategyId = *task.GetStrategyId()
	}

	task.SetMessage(message)
	h.publish(task, taskEvent)
}
