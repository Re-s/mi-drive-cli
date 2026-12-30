package main

import (
	"context"
	"sync"
)

type uploadJob struct {
	src, parent, name string
	index             int
}

// A fixed worker pool bounds both transfer and hashing concurrency. All workers
// are joined before returning; the originating error wins over cancellation.
func runUploadJobs(ctx context.Context, jobs []uploadJob, workers int, run func(context.Context, uploadJob) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if workers > len(jobs) {
		workers = len(jobs)
	}
	var mu sync.Mutex
	var firstErr error
	next := 0
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if ctx.Err() != nil || next == len(jobs) {
					mu.Unlock()
					return
				}
				job := jobs[next]
				next++
				mu.Unlock()
				if err := run(ctx, job); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
						cancel()
					}
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	return ctx.Err()
}

func (b *app) parallelUpload(args []string, parent string) error {
	// Prepare the directory hierarchy serially, preserving the same parent IDs
	// as recursive upload. File contents are transferred only after planning.
	planner := *b
	planner.rows = nil
	var jobs []uploadJob
	planner.uploadSubmit = func(src, parent, name string) error {
		jobs = append(jobs, uploadJob{src: src, parent: parent, name: name, index: len(jobs)})
		return nil
	}
	for _, src := range args {
		if err := planner.upload(src, parent, b.o.name); err != nil {
			b.rows = append(b.rows, planner.rows...)
			return err
		}
	}
	b.rows = append(b.rows, planner.rows...)
	// Each worker owns its app/results; only client and synchronized progress
	// are shared. Merge after joining to avoid racing command output.
	rows := make([][]result, len(jobs))
	err := runUploadJobs(b.ctx, jobs, b.o.uploadWorkers, func(ctx context.Context, job uploadJob) error {
		worker := *b
		worker.ctx, worker.rows = ctx, nil
		worker.uploadSubmit, worker.uploadFileOnly = nil, true
		err := worker.upload(job.src, job.parent, job.name)
		rows[job.index] = worker.rows
		return err
	})
	for _, batch := range rows {
		b.rows = append(b.rows, batch...)
	}
	return err
}
