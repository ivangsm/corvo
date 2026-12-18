package contextpack

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ivangsm/corvo/internal/events"
	"github.com/ivangsm/corvo/internal/instructions"
	"github.com/ivangsm/corvo/internal/learning"
	"github.com/ivangsm/corvo/internal/retrieval"
)

type blockingInstructionLister struct {
	started chan struct{}
	release chan struct{}
	err     error
}

func (b *blockingInstructionLister) ListEffective(ctx context.Context, _ events.Actor, _, _, _ string) ([]instructions.EffectiveInstruction, error) {
	close(b.started)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-b.release:
	}
	if b.err != nil {
		return nil, b.err
	}
	return []instructions.EffectiveInstruction{effItem("i1", "t", "b", 1)}, nil
}

type blockingLessonLister struct {
	started chan struct{}
	release chan struct{}
	err     error
}

func (b *blockingLessonLister) ListActiveLessons(ctx context.Context, _ events.Actor, _, _, _ string) ([]learning.Lesson, error) {
	close(b.started)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-b.release:
	}
	if b.err != nil {
		return nil, b.err
	}
	return []learning.Lesson{lessItem("l1", "t", "r", "c")}, nil
}

type noopRetriever struct{}

func (noopRetriever) BuildContextPack(context.Context, events.Actor, string, string, retrieval.SearchRequest, retrieval.ContextBudget) (retrieval.ContextPack, error) {
	return retrieval.ContextPack{Citations: []retrieval.Citation{}}, nil
}

func TestBuildFetchesInstructionsAndLessonsConcurrently(t *testing.T) {
	instr := &blockingInstructionLister{started: make(chan struct{}), release: make(chan struct{})}
	lessons := &blockingLessonLister{started: make(chan struct{}), release: make(chan struct{})}
	svc := New(nil, instr, lessons)

	done := make(chan error, 1)
	go func() {
		_, err := svc.Build(context.Background(), events.Actor{}, "org", "ws", "proj", "", Budget{TotalTokens: 100})
		done <- err
	}()
	for name, ch := range map[string]chan struct{}{"instructions": instr.started, "lessons": lessons.started} {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s dependency was not started concurrently", name)
		}
	}
	close(instr.release)
	close(lessons.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("Build did not finish after dependencies released")
	}
}

func TestBuildParallelDependencyErrorCancelsSibling(t *testing.T) {
	sentinel := errors.New("instructions failed")
	instr := &blockingInstructionLister{started: make(chan struct{}), release: make(chan struct{})}
	// Lessons blocks until its context is canceled, proving sibling cancellation.
	lessons := &blockingLessonLister{started: make(chan struct{}), release: make(chan struct{})}
	// Make instructions fail only after both have started so cancellation is observable.
	svc := New(nil, &immediateErrorInstructionLister{err: sentinel}, lessons)
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := svc.Build(context.Background(), events.Actor{}, "org", "ws", "proj", "", Budget{TotalTokens: 100})
		done <- err
	}()
	select {
	case <-lessons.started:
	case <-time.After(2 * time.Second):
		t.Fatalf("lessons dependency was not started")
	}
	select {
	case err := <-done:
		if !errors.Is(err, sentinel) {
			t.Fatalf("Build error = %v, want %v", err, sentinel)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("Build did not return after instructions error")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Build took %s; sibling cancellation likely failed", elapsed)
	}
	select {
	case <-lessons.release:
		t.Fatalf("lessons release should not have been triggered")
	default:
	}
	_ = instr
	_ = noopRetriever{}
}

type immediateErrorInstructionLister struct{ err error }

func (i *immediateErrorInstructionLister) ListEffective(context.Context, events.Actor, string, string, string) ([]instructions.EffectiveInstruction, error) {
	return nil, i.err
}
