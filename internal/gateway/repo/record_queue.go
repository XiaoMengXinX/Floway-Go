package repo

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

type recordQueue struct {
	mu        sync.Mutex
	running   bool
	pending   []*recordJob
	nextBatch time.Time
}

type recordJob struct {
	batch      []Statement
	autocommit bool
	done       chan struct{}
	changes    []int64
	err        error
}

func (d *database) recordOne(ctx context.Context, s Statement) error {
	_, err := d.enqueueRecord(ctx, recordJob{batch: []Statement{s}, autocommit: true})
	return err
}

func (d *database) record(ctx context.Context, batch ...Statement) ([]int64, error) {
	return d.enqueueRecord(ctx, recordJob{batch: batch})
}

func (d *database) writeRecord(ctx context.Context, j *recordJob) ([]int64, error) {
	if j.autocommit {
		n, err := execute(ctx, d.db, j.batch[0])
		if err != nil {
			return nil, err
		}
		return []int64{n}, nil
	}
	return d.batch(ctx, j.batch...)
}

// Let related writes arrive together after an idle period. Under load,
// space out transaction starts so readers can use the single connection.
const (
	recordBurst    = time.Millisecond
	recordInterval = 20 * time.Millisecond
)

func (d *database) enqueueRecord(ctx context.Context, job recordJob) ([]int64, error) {
	if ctx.Done() != nil || !sqldb.IsFile(d.db) {
		return d.writeRecord(ctx, &job)
	}
	job.done = make(chan struct{})
	q := &d.records
	q.mu.Lock()
	q.pending = append(q.pending, &job)
	if !q.running {
		q.running = true
		first := time.Now().Add(recordBurst)
		if q.nextBatch.After(first) {
			first = q.nextBatch
		}
		go d.drainRecords(first)
	}
	q.mu.Unlock()
	<-job.done
	return job.changes, job.err
}

func (d *database) drainRecords(deadline time.Time) {
	q := &d.records
	for {
		time.Sleep(time.Until(deadline))
		q.mu.Lock()
		jobs := q.pending
		q.pending = nil
		deadline = time.Now().Add(recordInterval)
		q.mu.Unlock()
		d.writeRecords(jobs)

		q.mu.Lock()
		if len(q.pending) == 0 {
			q.nextBatch = deadline
			q.running = false
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
	}
}

func (d *database) writeRecords(jobs []*recordJob) {
	ctx := context.Background()
	separate := len(jobs) == 1 && jobs[0].autocommit
	var err error
	if !separate {
		var tx *sql.Tx
		tx, err = d.db.BeginTx(ctx, nil)
		if err == nil {
			// Include records that arrived while readers held the connection.
			q := &d.records
			q.mu.Lock()
			jobs = append(jobs, q.pending...)
			q.pending = nil
			q.mu.Unlock()
			separate, err = commitRecords(ctx, tx, jobs)
			separate = separate && len(jobs) > 1
		}
	}
	for _, j := range jobs {
		if separate {
			j.changes, j.err = d.writeRecord(ctx, j)
		} else if err != nil {
			j.changes, j.err = nil, err
		}
		close(j.done)
	}
}

// Replay independently only when the entire transaction was rolled back.
// An uncertain commit could otherwise charge a request twice.
func commitRecords(ctx context.Context, tx *sql.Tx, jobs []*recordJob) (bool, error) {
	var err error
	defer tx.Rollback()
	for _, j := range jobs {
		j.changes = make([]int64, len(j.batch))
		for i, s := range j.batch {
			j.changes[i], err = execute(ctx, tx, s)
			if err != nil {
				return sqldb.RollbackBeforeCommit(tx), err
			}
		}
	}
	err = tx.Commit()
	return sqldb.RolledBack(err), err
}
