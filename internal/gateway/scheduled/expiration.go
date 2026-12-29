package scheduled

import (
	"context"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const (
	claimTimeoutMS              = 3600000
	errorRetryMS                = 60000
	partialRetryMS              = 1
	responsesBatchSize          = 100
	dumpBatchSize               = 50
	SweepUnitsPerTick           = 4
	MaxFilesRetiredPerSweepUnit = max(responsesBatchSize, dumpBatchSize*2)
	backfillRowsPerTick         = 500
	fileDeleteBatchSize         = MaxFilesRetiredPerSweepUnit * SweepUnitsPerTick
	stateBatchSize              = 500
	stateMaxBatches             = 20
)

type expirationQueue interface {
	BackfillCleanupTracking(context.Context, float64) error
	Claim(context.Context, string, int64, int64) (*repo.ExpirationSweepClaim, error)
	Complete(context.Context, string, int64, repo.ExpirationSweepCompletion) error
}
type responseStore interface {
	DeleteExpiredBatch(context.Context, string, int64, int64) (int64, error)
	FindOldestRefreshedAt(context.Context, string) (*int64, error)
}
type spilledStore interface {
	ClaimCollectible(context.Context, string, int64, int64, int64) ([]string, error)
	Acknowledge(context.Context, string) (int64, error)
}

func (r *Runner) findNextResponsesCleanupAt(ctx context.Context, keyID string) (*int64, error) {
	key, err := r.db.APIKeys.GetByID(ctx, keyID)
	if err != nil || key == nil {
		return nil, err
	}
	layers, err := r.db.ClientSettings.GetEffectiveLayers(ctx, key.UserID, keyID)
	if err != nil {
		return nil, err
	}
	retention := contracts.ResolveClientSettings(&layers.Global, &layers.User, &layers.Key).OpenAIResponsesRetentionSeconds.Value
	if retention == 0 {
		return nil, nil
	}
	oldest, err := oldestResponse(ctx, keyID, r.items, r.snapshots)
	if err != nil {
		return nil, err
	}
	if oldest == nil {
		return nil, nil
	}
	due := *oldest + retention*1000 + repo.OpenAIResponsesRefreshGranularityMS + 1
	return &due, nil
}

func oldestResponse(ctx context.Context, keyID string, stores ...responseStore) (*int64, error) {
	type result struct {
		at  *int64
		err error
	}
	results := make(chan result, len(stores))
	for _, store := range stores {
		go func() {
			at, err := store.FindOldestRefreshedAt(ctx, keyID)
			results <- result{at, err}
		}()
	}
	var oldest *int64
	for range stores {
		r := <-results
		if r.err != nil {
			return nil, r.err
		}
		if r.at != nil && (oldest == nil || *r.at < *oldest) {
			oldest = r.at
		}
	}
	return oldest, nil
}

type completion = repo.ExpirationSweepCompletion

func (r *Runner) sweepResponses(ctx context.Context, keyID string, now int64) (completion, error) {
	snapshots, err := r.snapshots.DeleteExpiredBatch(ctx, keyID, now, responsesBatchSize)
	if err != nil {
		return completion{}, err
	}
	items, err := r.items.DeleteExpiredBatch(ctx, keyID, now, responsesBatchSize)
	if err != nil {
		return completion{}, err
	}
	if snapshots >= responsesBatchSize || items >= responsesBatchSize {
		return completion{Kind: "partial", RetryAt: now + partialRetryMS}, nil
	}
	due, err := r.findNextResponsesCleanupAt(ctx, keyID)
	return completion{Kind: "drained", NextDueAt: due}, err
}

func (r *Runner) sweepDumps(ctx context.Context, keyID string, now int64) (completion, error) {
	store, err := r.dumps()
	if err != nil {
		return completion{}, err
	}
	count, err := store.DeleteExpiredBatch(ctx, keyID, now, dumpBatchSize)
	if err != nil {
		return completion{}, err
	}
	if count >= dumpBatchSize {
		return completion{Kind: "partial", RetryAt: now + partialRetryMS}, nil
	}
	drained := completion{Kind: "drained"}
	key, err := r.db.APIKeys.GetByID(ctx, keyID)
	if err != nil || key == nil || key.DumpRetentionSeconds == nil {
		return drained, err
	}
	oldest, err := store.FindOldestCreatedAt(ctx, keyID)
	if err != nil || oldest == nil {
		return drained, err
	}
	due := *oldest + *key.DumpRetentionSeconds*1000 + 1
	drained.NextDueAt = &due
	return drained, nil
}

var adapters = map[string]func(*Runner, context.Context, string, int64) (completion, error){
	"responses": (*Runner).sweepResponses,
	"dumps":     (*Runner).sweepDumps,
}

func isObjectPrototypeProperty(name string) bool {
	switch name {
	case "constructor", "__defineGetter__", "__defineSetter__", "hasOwnProperty",
		"__lookupGetter__", "__lookupSetter__", "isPrototypeOf", "propertyIsEnumerable",
		"toString", "valueOf", "__proto__", "toLocaleString":
		return true
	}
	return false
}

func (r *Runner) SweepExpirations(ctx context.Context, now int64) error {
	if err := r.queue.BackfillCleanupTracking(ctx, backfillRowsPerTick); err != nil {
		return err
	}
	for range SweepUnitsPerTick {
		token := r.uuid()
		claim, err := r.queue.Claim(ctx, token, now, now-claimTimeoutMS)
		if err != nil || claim == nil {
			return err
		}
		var result completion
		if sweep, ok := adapters[claim.Domain]; ok {
			result, err = sweep(r, ctx, claim.KeyID, now)
		} else if isObjectPrototypeProperty(claim.Domain) {
			err = jsonx.TypeErrorf("adapters[claim.domain].sweepKey is not a function")
		} else {
			err = jsonx.TypeErrorf("Cannot read properties of undefined (reading 'sweepKey')")
		}
		if err == nil {
			err = r.queue.Complete(ctx, token, claim.Revision, result)
		}
		if err != nil {
			retry := completion{Kind: "partial", RetryAt: now + errorRetryMS}
			if e := r.queue.Complete(ctx, token, claim.Revision, retry); e != nil {
				return e
			}
			r.log("[scheduled] "+claim.Domain+" expiration failed", claim.KeyID, err)
		}
	}
	return nil
}

func (r *Runner) CollectSpilledFiles(ctx context.Context, now int64) error {
	token := r.uuid()
	keys, err := r.spilled.ClaimCollectible(ctx, token, now, now-claimTimeoutMS, fileDeleteBatchSize)
	if err != nil || len(keys) == 0 {
		return err
	}
	if err = r.deleteFiles(ctx, keys); err != nil {
		return err
	}
	n, err := r.spilled.Acknowledge(ctx, token)
	if err != nil {
		return err
	}
	if n != int64(len(keys)) {
		return fmt.Errorf("Spilled-file collection acknowledged %d of %d claimed files", n, len(keys))
	}
	return nil
}

func (r *Runner) SweepUpstreamResponsesState(ctx context.Context, now int64) (int64, error) {
	var total int64
	for range stateMaxBatches {
		count, err := r.deleteState(ctx, now, stateBatchSize)
		if err != nil {
			return 0, err
		}
		total += count
		if count < stateBatchSize {
			break
		}
	}
	return total, nil
}
