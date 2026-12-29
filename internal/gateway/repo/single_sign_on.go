package repo

import (
	"context"
	"errors"
	"math"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type SingleSignOnSettings struct {
	Enabled         bool
	ProviderName    string
	Issuer          string
	ClientID        string
	ClientSecret    string
	PublicOrigin    string
	Scopes          string
	DefaultGroupIDs []int64
	SessionTTLHours int64
}

type SingleSignOnStore struct{ *database }

func (s *SingleSignOnStore) Get(ctx context.Context) (SingleSignOnSettings, error) {
	rows, err := queryAll(ctx, s.database, readSingleSignOn, `SELECT enabled, provider_name, issuer, client_id, client_secret, public_origin,
		scopes, default_group_ids_json, session_ttl_hours FROM single_sign_on_settings WHERE id = 1`)
	if err != nil {
		return SingleSignOnSettings{}, err
	}
	if len(rows) == 0 {
		return SingleSignOnSettings{}, errors.New("single_sign_on_settings singleton row missing")
	}
	return rows[0], nil
}

func readSingleSignOn(scan scanFunc) (SingleSignOnSettings, error) {
	var v SingleSignOnSettings
	var enabled int64
	var raw string
	if err := scan(&enabled, &v.ProviderName, &v.Issuer, &v.ClientID, &v.ClientSecret, &v.PublicOrigin, &v.Scopes, &raw, &v.SessionTTLHours); err != nil {
		return v, err
	}
	v.Enabled = enabled == 1
	value, err := parseStoredJSON(raw, "single_sign_on_settings.default_group_ids_json is malformed")
	if err != nil {
		return v, err
	}
	const invalid = errorText("single_sign_on_settings.default_group_ids_json must be a JSON array of positive integers")
	a, ok := value.(*jsonx.Array)
	if !ok {
		return v, invalid
	}
	v.DefaultGroupIDs = make([]int64, a.Len())
	for i, item := range a.All() {
		f, ok := jsonx.ReadFinite(item)
		if !ok || f <= 0 || math.Trunc(f) != f {
			return v, invalid
		}
		if f >= 1<<63 {
			v.DefaultGroupIDs[i] = -int64(math.Float64bits(f))
		} else {
			v.DefaultGroupIDs[i] = int64(f)
		}
	}
	return v, nil
}

// DefaultGroupIDArray preserves JS numbers outside the range of SQLite IDs.
func (v SingleSignOnSettings) DefaultGroupIDArray() *jsonx.Array {
	ids := jsonx.NewArray()
	for _, id := range v.DefaultGroupIDs {
		ids.Append(jsonx.Float(restoreID(id)))
	}
	return ids
}

func (s *SingleSignOnStore) Save(ctx context.Context, v SingleSignOnSettings) error {
	_, err := s.exec(ctx, `UPDATE single_sign_on_settings SET enabled=?, provider_name=?, issuer=?, client_id=?, client_secret=?,
		public_origin=?, scopes=?, default_group_ids_json=?, session_ttl_hours=?, updated_at=`+sqlNow+` WHERE id=1`,
		v.Enabled, v.ProviderName, v.Issuer, v.ClientID, v.ClientSecret, v.PublicOrigin, v.Scopes, encodeJSON(v.DefaultGroupIDArray()), v.SessionTTLHours)
	return err
}
