package engine

import (
	"context"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"
)

type Pipeline interface {
	Name() string
	Execute(ctx context.Context, payload map[string]any) (string, error)
}

type Job struct {
	ID             string
	IdempotencyKey string
	PipelineName   string
	Payload        map[string]any
	CreatedAt      time.Time
}

type ActiveJobInfo struct {
	ID             string    `json:"id"`
	IdempotencyKey string    `json:"idempotency_key"`
	PipelineName   string    `json:"pipeline"`
	StartedAt      time.Time `json:"started_at"`
}

type Dispatcher struct {
	store       *Store
	worktrees   *WorktreeManager
	pipelines   map[string]Pipeline
	queue       chan Job
	workerCount int
	notifier    func(job Job, result string, err error)

	mu        sync.RWMutex
	active    map[string]ActiveJobInfo
	wg        sync.WaitGroup
	ctx       context.Context
	cancel    context.CancelFunc
}

func NewDispatcher(workerCount int, store *Store, worktrees *WorktreeManager, notifier func(job Job, result string, err error)) *Dispatcher {
	ctx, cancel := context.WithCancel(context.Background())
	return &Dispatcher{
		store:       store,
		worktrees:   worktrees,
		pipelines:   make(map[string]Pipeline),
		queue:       make(chan Job, 100),
		workerCount: workerCount,
		notifier:    notifier,
		active:      make(map[string]ActiveJobInfo),
		ctx:         ctx,
		cancel:      cancel,
	}
}

func (d *Dispatcher) RegisterPipeline(p Pipeline) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pipelines[p.Name()] = p
}

func (d *Dispatcher) Start() {
	for i := range d.workerCount {
		d.wg.Add(1)
		go d.worker(i + 1)
	}
}

func (d *Dispatcher) Submit(job Job) error {
	select {
	case <-d.ctx.Done():
		return fmt.Errorf("dispatcher stopped")
	case d.queue <- job:
		return nil
	default:
		return fmt.Errorf("worker queue full")
	}
}

func (d *Dispatcher) worker(id int) {
	defer d.wg.Done()

	for {
		select {
		case <-d.ctx.Done():
			return
		case job, ok := <-d.queue:
			if !ok {
				return
			}
			d.process(job)
		}
	}
}

func (d *Dispatcher) process(job Job) {
	d.store.MarkRunning(job.IdempotencyKey)

	d.mu.Lock()
	p, hasPipeline := d.pipelines[job.PipelineName]
	d.active[job.ID] = ActiveJobInfo{
		ID:             job.ID,
		IdempotencyKey: job.IdempotencyKey,
		PipelineName:   job.PipelineName,
		StartedAt:      time.Now(),
	}
	d.mu.Unlock()

	defer func() {
		d.mu.Lock()
		delete(d.active, job.ID)
		d.mu.Unlock()
	}()

	if !hasPipeline {
		err := fmt.Errorf("unknown pipeline: %s", job.PipelineName)
		d.store.MarkFailed(job.IdempotencyKey, err.Error())
		if d.notifier != nil {
			d.notifier(job, "", err)
		}
		return
	}

	payloadWithID := make(map[string]any, len(job.Payload)+1)
	for k, v := range job.Payload {
		payloadWithID[k] = v
	}
	payloadWithID["job_id"] = job.ID

	result, err := p.Execute(d.ctx, payloadWithID)
	if err != nil {
		log.Printf("[Dispatcher] Job %s failed: %v", job.ID, err)
		d.store.MarkFailed(job.IdempotencyKey, err.Error())
		if d.notifier != nil {
			d.notifier(job, "", err)
		}
		return
	}

	log.Printf("[Dispatcher] Job %s succeeded", job.ID)
	d.store.MarkSuccess(job.IdempotencyKey, result)
	if d.notifier != nil {
		d.notifier(job, result, nil)
	}
}

// ListPipelines returns sorted registered pipeline names.
func (d *Dispatcher) ListPipelines() []string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]string, 0, len(d.pipelines))
	for name := range d.pipelines {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (d *Dispatcher) ListActiveJobs() []ActiveJobInfo {
	d.mu.RLock()
	defer d.mu.RUnlock()

	res := make([]ActiveJobInfo, 0, len(d.active))
	for _, v := range d.active {
		res = append(res, v)
	}
	return res
}

func (d *Dispatcher) Shutdown() {
	d.cancel()
	close(d.queue)
	d.wg.Wait()
	d.worktrees.CleanupAll()
}
