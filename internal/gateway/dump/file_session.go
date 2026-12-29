package dump

import (
	"context"
	"io"
	"strconv"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

func (s *FileDumpStore) stageBlob(ctx context.Context, keyID, id, bucket string, index int) (string, error) {
	key := s.bodyPath(keyID, bucket, id, "blob."+strconv.Itoa(index))
	_, err := s.db.ExecContext(ctx, `INSERT INTO spilled_files(file_key,owner_kind,owner_key,state,collect_after)
 VALUES(?,'dump-blob',json_array(?,?,?),'staged',?)`, key, keyID, id, index, s.now()+repo.SpilledFileStageGraceMS)
	return key, sqldb.AsError(err)
}

func (s *FileDumpStore) release(ctx context.Context, key string) {
	result, err := s.db.ExecContext(ctx, `UPDATE spilled_files SET state='retired',collect_after=0
 WHERE file_key=? AND state='staged' AND claim_token IS NULL`, key)
	if err != nil {
		return
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return
	}
	if s.files.DeleteKeys(ctx, []string{key}) == nil {
		s.db.ExecContext(ctx, `DELETE FROM spilled_files WHERE file_key=? AND state='retired' AND claim_token IS NULL`, key)
	}
}

func (s *FileDumpStore) CreateSession(keyID, id string, startedAt int64) SpillSession {
	bucket := hourBucket(startedAt)
	var mu sync.Mutex
	var staged []string
	allocate := func(ctx context.Context, blob bool, index int) (string, error) {
		var key string
		var err error
		if blob {
			key, err = s.stageBlob(ctx, keyID, id, bucket, index)
		} else {
			var keys [3]string
			keys, err = s.stage(ctx, keyID, id, bucket, [3]string{"bytes"})
			key = keys[0]
		}
		if err != nil {
			return "", err
		}
		mu.Lock()
		staged = append(staged, key)
		mu.Unlock()
		return key, nil
	}
	upload := func(ctx context.Context, key string, raw io.Reader) error {
		err := s.putGzipStream(ctx, key, raw)
		if err != nil {
			s.release(context.WithoutCancel(ctx), key)
		}
		return err
	}
	discard := func(ctx context.Context) error {
		mu.Lock()
		keys := staged
		staged = nil
		mu.Unlock()
		for _, key := range keys {
			s.release(ctx, key)
		}
		return nil
	}
	return newSpillSession(s.threshold, allocate, upload, discard)
}
