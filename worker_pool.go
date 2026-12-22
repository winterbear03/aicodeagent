package main

import (
	"errors"
	"slices"
	"sync"

	"aicodeagent/models"
)

var (
	errPoolFull   = errors.New("任务队列已满，请稍后重试")
	errPoolClosed = errors.New("服务正在关闭")
)

type taskPool struct {
	mu        sync.Mutex
	changed   *sync.Cond
	queue     []models.Task
	active    map[string]bool
	preparing int
	limit     int
	closed    bool
	workers   sync.WaitGroup
}

func newTaskPool(n, limit int, run func(models.Task)) *taskPool {
	if n < 1 || limit < 1 {
		panic("worker count and queue capacity must be positive")
	}
	p := &taskPool{limit: limit, active: make(map[string]bool)}
	p.changed = sync.NewCond(&p.mu)
	for range n {
		p.workers.Go(func() {
			for {
				task, ok := p.next()
				if !ok {
					return
				}
				run(task)
				p.mu.Lock()
				delete(p.active, task.ConversationID)
				if p.closed {
					p.changed.Broadcast()
				} else {
					p.changed.Signal()
				}
				p.mu.Unlock()
			}
		})
	}
	return p
}

// 先预留容量，再在锁外写库。成功入队的顺序决定同会话执行顺序。
func (p *taskPool) submit(task models.Task, prepare func(*models.Task) error) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return errPoolClosed
	}
	if len(p.queue)+p.preparing >= p.limit {
		p.mu.Unlock()
		return errPoolFull
	}
	p.preparing++
	p.mu.Unlock()

	queued := false
	defer func() {
		p.mu.Lock()
		p.preparing--
		if queued {
			p.queue = append(p.queue, task)
		}
		if p.closed {
			p.changed.Broadcast()
		} else if queued {
			p.changed.Signal()
		}
		p.mu.Unlock()
	}()
	if prepare != nil {
		if err := prepare(&task); err != nil {
			return err
		}
	}
	queued = true
	return nil
}

func (p *taskPool) next() (models.Task, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for {
		// 跳过执行中的会话，避免其追问占住其他 Worker。
		for i, task := range p.queue {
			if !p.active[task.ConversationID] {
				p.active[task.ConversationID] = true
				p.queue = slices.Delete(p.queue, i, i+1)
				return task, true
			}
		}
		if p.closed && p.preparing == 0 && len(p.queue) == 0 {
			return models.Task{}, false
		}
		p.changed.Wait()
	}
}

func (p *taskPool) stop() {
	p.mu.Lock()
	p.closed = true
	p.changed.Broadcast()
	p.mu.Unlock()
	p.workers.Wait()
}
