package repo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

type PluginStorageScope struct{ PluginID, Generation string }
type PluginInvocationLease struct {
	Scope PluginStorageScope
	Token string
}

const invocationLeaseTTLSeconds = 120
const currentPluginStorageScope = `plugin_id=? AND generation=? AND EXISTS (SELECT 1 FROM plugins WHERE id=plugin_storage_scopes.plugin_id AND enabled=1 AND archive_incompatible=0 AND server_status='active')`

func (s *PluginStore) AcquireInvocationLease(ctx context.Context, scope PluginStorageScope) (*PluginInvocationLease, error) {
	var b [32]byte
	if _, e := rand.Read(b[:]); e != nil {
		return nil, e
	}
	l := &PluginInvocationLease{scope, hex.EncodeToString(b[:])}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, sqldb.AsError(e)
	}
	defer tx.Rollback()
	if _, e = execute(ctx, tx, statement("DELETE FROM plugin_invocation_leases WHERE expires_at<=unixepoch()")); e != nil {
		return nil, e
	}
	n, e := executeCount(ctx, tx, statement("INSERT INTO plugin_invocation_leases(plugin_id,generation,token,expires_at) SELECT plugin_id,generation,?,unixepoch()+? FROM plugin_storage_scopes WHERE "+currentPluginStorageScope, l.Token, invocationLeaseTTLSeconds, scope.PluginID, scope.Generation))
	if e != nil || n != 1 {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, sqldb.AsError(e)
	}
	return l, nil
}
func (s *PluginStore) RenewInvocationLease(ctx context.Context, l PluginInvocationLease) (bool, error) {
	n, e := executeCount(ctx, s.db, statement("UPDATE plugin_invocation_leases SET expires_at=unixepoch()+? WHERE plugin_id=? AND generation=? AND token=? AND expires_at>unixepoch() AND EXISTS(SELECT 1 FROM plugin_storage_scopes WHERE "+currentPluginStorageScope+")", invocationLeaseTTLSeconds, l.Scope.PluginID, l.Scope.Generation, l.Token, l.Scope.PluginID, l.Scope.Generation))
	return n == 1, e
}
func (s *PluginStore) ReleaseInvocationLease(ctx context.Context, l PluginInvocationLease) error {
	_, e := execute(ctx, s.db, statement("DELETE FROM plugin_invocation_leases WHERE plugin_id=? AND generation=? AND token=?", l.Scope.PluginID, l.Scope.Generation, l.Token))
	return e
}
