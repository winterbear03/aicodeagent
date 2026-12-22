package main

import (
	"aicodeagent/models"
	"errors"
	"testing"
	"time"
)

func TestConversationScheduling(t *testing.T) {
	started := make(chan string, 3)
	release := make(chan struct{})
	p := newTaskPool(2, 3, func(task models.Task) {
		started <- task.ID
		if task.ID == "a1" {
			<-release
		}
	})
	defer p.stop()
	defer close(release)
	for _, id := range []string{"a1", "a2", "b1"} {
		if err := p.submit(models.Task{ID: id, ConversationID: id[:1]}, nil); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	for range 2 {
		select {
		case id := <-started:
			seen[id] = true
		case <-time.After(3 * time.Second):
			t.Fatal("independent conversation blocked")
		}
	}
	if !seen["a1"] || !seen["b1"] {
		t.Fatalf("started: %v", seen)
	}
	release <- struct{}{}
	p.stop()
	select {
	case id := <-started:
		if id != "a2" {
			t.Fatal(id)
		}
	default:
		t.Fatal("queued task not drained")
	}
	if !errors.Is(p.submit(models.Task{}, nil), errPoolClosed) {
		t.Fatal("accepted after stop")
	}
}

func TestPoolAdmission(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	p := newTaskPool(1, 1, func(models.Task) { started <- struct{}{}; <-release })
	defer p.stop()
	defer close(release)
	task := models.Task{ConversationID: "a"}
	failed := errors.New("db failed")
	if err := p.submit(task, func(*models.Task) error { return failed }); err != failed {
		t.Fatal(err)
	}
	if err := p.submit(task, nil); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := p.submit(task, nil); err != nil {
		t.Fatal(err)
	}
	err := p.submit(task, func(*models.Task) error { t.Fatal("persisted rejected task"); return nil })
	if !errors.Is(err, errPoolFull) {
		t.Fatal(err)
	}
}

func TestStopDuringAdmission(t *testing.T) {
	ran := make(chan string, 1)
	p := newTaskPool(2, 1, func(t models.Task) { ran <- t.ID })
	preparing := make(chan struct{})
	release := make(chan struct{})
	submitted := make(chan error, 1)
	go func() {
		submitted <- p.submit(models.Task{ID: "reserved"}, func(*models.Task) error {
			close(preparing)
			<-release
			return nil
		})
	}()
	<-preparing
	stopped := make(chan struct{})
	go func() { p.stop(); close(stopped) }()
	p.mu.Lock()
	for !p.closed {
		p.changed.Wait()
	}
	p.mu.Unlock()
	err := p.submit(models.Task{}, nil)
	close(release)
	if err != errPoolClosed {
		t.Fatal(err)
	}
	if err := <-submitted; err != nil {
		t.Fatal(err)
	}
	<-stopped
	select {
	case id := <-ran:
		if id != "reserved" {
			t.Fatal(id)
		}
	default:
		t.Fatal("lost accepted task")
	}
}
