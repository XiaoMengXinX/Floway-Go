package repo

import "context"

func (s *ScopedPluginStorage) KVDeleteAll(ctx context.Context) error {
	_, err := s.exec(ctx, "DELETE FROM plugin_kv WHERE plugin_id=?", s.id)
	return err
}

func (s *ScopedPluginStorage) FileDeleteAll(ctx context.Context) ([]string, error) {
	return queryAllOn(ctx, s.db, readColumn[string], "DELETE FROM plugin_files WHERE plugin_id=? RETURNING storage_key", s.id)
}
