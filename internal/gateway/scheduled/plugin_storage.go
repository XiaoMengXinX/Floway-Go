package scheduled

import "context"

func (r *Runner) SweepPluginStorage(ctx context.Context, now int64) error {
	const batch = 500
	const maxBatches = 20
	store := r.db.PluginStorage
	for range maxBatches {
		n, err := store.KVDeleteExpired(ctx, now, batch)
		if err != nil {
			return err
		}
		if n < batch {
			break
		}
	}
	for range maxBatches {
		keys, err := store.FileDeleteExpired(ctx, now, batch)
		if err != nil {
			return err
		}
		if len(keys) > 0 {
			if err = r.deleteFiles(ctx, keys); err != nil {
				return err
			}
		}
		if len(keys) < batch {
			break
		}
	}
	return nil
}
