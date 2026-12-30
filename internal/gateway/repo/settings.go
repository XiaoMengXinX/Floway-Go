package repo

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
)

// UserPreferencesRecord is the preferences of a user.
type UserPreferencesRecord struct {
	UserID      int64
	Preferences contracts.UserPreferences
}

// UserPreferencesStore stores the dashboard settings of users.
type UserPreferencesStore struct{ *database }

func readUserPreferences(scan scanFunc) (UserPreferencesRecord, error) {
	var record UserPreferencesRecord
	var raw string
	err := scan(&record.UserID, &raw)
	if err != nil {
		return record, err
	}
	record.Preferences, err = contracts.ParseStoredUserPreferences(raw, fmt.Sprintf("user_preferences.user_id=%d", record.UserID))
	return record, err
}

// Get returns the defaults for a user without preferences.
func (s *UserPreferencesStore) Get(ctx context.Context, userID int64) (contracts.UserPreferences, error) {
	if err := s.before(ctx, "userPreferences.get"); err != nil {
		return contracts.UserPreferences{}, err
	}
	records, err := queryAll(ctx, s.database, readUserPreferences,
		"SELECT user_id, preferences_json FROM user_preferences WHERE user_id = ?", userID)
	if err != nil {
		return contracts.UserPreferences{}, err
	}
	if len(records) == 0 {
		return contracts.DefaultUserPreferences(), nil
	}
	return records[0].Preferences, nil
}

// Save replaces the preferences of a user.
func (s *UserPreferencesStore) Save(ctx context.Context, userID int64, preferences contracts.UserPreferences) error {
	_, err := s.exec(ctx, `INSERT INTO user_preferences (user_id, preferences_json, updated_at) VALUES (?, ?, `+sqlNow+`)
		ON CONFLICT (user_id) DO UPDATE SET preferences_json = excluded.preferences_json, updated_at = excluded.updated_at`,
		userID, preferences.Serialize())
	return err
}

// ListAll returns what is stored in the order of the user ids.
func (s *UserPreferencesStore) ListAll(ctx context.Context) ([]UserPreferencesRecord, error) {
	return queryAll(ctx, s.database, readUserPreferences, "SELECT user_id, preferences_json FROM user_preferences ORDER BY user_id")
}

// DeleteAll returns all users to the defaults.
func (s *UserPreferencesStore) DeleteAll(ctx context.Context) error {
	_, err := s.exec(ctx, "DELETE FROM user_preferences")
	return err
}

// SiteSettings are the settings of the dashboard for everybody.
type SiteSettings struct {
	SiteName                  *string // from 1 to 64 characters; nil for the default
	PublicOrigin              *string
	OffloadLargeRequestFields *bool
}

// SiteSettingsStore stores the site settings.
type SiteSettingsStore struct{ *database }

// Get returns the settings.
func (s *SiteSettingsStore) Get(ctx context.Context) (SiteSettings, error) {
	settings, err := queryAll(ctx, s.database, func(scan scanFunc) (SiteSettings, error) {
		var site SiteSettings
		err := scan(&site.SiteName, &site.PublicOrigin, &site.OffloadLargeRequestFields)
		return site, err
	}, "SELECT site_name, public_origin, offload_large_request_fields = 1 FROM site_settings WHERE id = 1")
	if err != nil {
		return SiteSettings{}, err
	}
	if len(settings) == 0 {
		return SiteSettings{}, errors.New("site_settings singleton row missing")
	}
	return settings[0], nil
}

// Save replaces the settings.
func (s *SiteSettingsStore) Save(ctx context.Context, settings SiteSettings) error {
	_, err := s.exec(ctx, "UPDATE site_settings SET site_name = ?, public_origin = ?, offload_large_request_fields = ?, updated_at = "+sqlNow+" WHERE id = 1",
		settings.SiteName, settings.PublicOrigin, settings.OffloadLargeRequestFields)
	return err
}

// GlobalScopeID is the scope id of [contracts.GlobalScope].
const GlobalScopeID = "global"

// ClientSettingsRecord is the client settings made in one scope. ScopeID is
// [GlobalScopeID], a decimal user id or an API key id.
type ClientSettingsRecord struct {
	Scope    contracts.SettingsScope
	ScopeID  string
	Settings contracts.ClientSettingsOverrides
}

// ClientSettingsLayers are the client settings that apply to an API key.
type ClientSettingsLayers struct {
	Global, User, Key contracts.ClientSettingsOverrides
}

// ClientSettingsStore stores client settings.
type ClientSettingsStore struct{ *database }

func (s *ClientSettingsStore) query(ctx context.Context, condition string, args ...any) ([]ClientSettingsRecord, error) {
	return queryClientSettings(ctx, s.db, condition, args...)
}

func queryClientSettings(ctx context.Context, q queryer, condition string, args ...any) ([]ClientSettingsRecord, error) {
	return queryAllOn(ctx, q, func(scan scanFunc) (ClientSettingsRecord, error) {
		var record ClientSettingsRecord
		var raw string
		err := scan((*string)(&record.Scope), &record.ScopeID, &raw)
		if err != nil {
			return record, err
		}
		record.Settings, err = contracts.ParseStoredClientSettingsOverrides(raw,
			"client_settings."+string(record.Scope)+":"+record.ScopeID)
		return record, err
	}, "SELECT scope, scope_id, settings_json FROM client_settings "+condition, args...)
}

// Get returns the settings made in a scope, which may be none.
func (s *ClientSettingsStore) Get(ctx context.Context, scope contracts.SettingsScope, scopeID string) (contracts.ClientSettingsOverrides, error) {
	record, err := first(s.query(ctx, "WHERE scope = ? AND scope_id = ?", string(scope), scopeID))
	return record.Settings, err
}

// GetEffectiveLayers returns the settings of all scopes that an API key is in.
func (s *ClientSettingsStore) GetEffectiveLayers(ctx context.Context, userID int64, apiKeyID string) (ClientSettingsLayers, error) {
	return s.getEffectiveLayers(ctx, s.db, userID, apiKeyID)
}

func (s *ClientSettingsStore) getEffectiveLayers(ctx context.Context, q queryer, userID int64, apiKeyID string) (ClientSettingsLayers, error) {
	records, err := queryClientSettings(ctx, q, `WHERE (scope = 'global' AND scope_id = 'global')
		OR (scope = 'user' AND scope_id = ?) OR (scope = 'key' AND scope_id = ?)`, strconv.FormatInt(userID, 10), apiKeyID)
	var layers ClientSettingsLayers
	for _, record := range records {
		switch record.Scope {
		case contracts.GlobalScope:
			layers.Global = record.Settings
		case contracts.UserScope:
			layers.User = record.Settings
		case contracts.KeyScope:
			layers.Key = record.Settings
		}
	}
	return layers, err
}

// ListByScope returns the settings of those scope ids that have any.
func (s *ClientSettingsStore) ListByScope(ctx context.Context, scope contracts.SettingsScope, scopeIDs []string) (map[string]contracts.ClientSettingsOverrides, error) {
	settings := map[string]contracts.ClientSettingsOverrides{}
	if len(scopeIDs) == 0 {
		return settings, nil
	}
	records, err := s.query(ctx, "WHERE scope = ? AND scope_id IN (SELECT value FROM json_each(?))", string(scope), jsonArray(scopeIDs))
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		settings[record.ScopeID] = record.Settings
	}
	return settings, nil
}

// Save replaces the settings of a scope.
func (s *ClientSettingsStore) Save(ctx context.Context, scope contracts.SettingsScope, scopeID string, settings contracts.ClientSettingsOverrides) error {
	if err := s.before(ctx, "clientSettings.save"); err != nil {
		return err
	}
	text, ok := settings.Serialize()
	if !ok {
		_, err := s.exec(ctx, "DELETE FROM client_settings WHERE scope = ? AND scope_id = ?", string(scope), scopeID)
		return err
	}
	_, err := s.exec(ctx, `INSERT INTO client_settings (scope, scope_id, settings_json, updated_at) VALUES (?, ?, ?, `+sqlNow+`)
		ON CONFLICT (scope, scope_id) DO UPDATE SET settings_json = excluded.settings_json, updated_at = excluded.updated_at`,
		string(scope), scopeID, text)
	return err
}

// ListAll returns everything in the order of scope and scope id.
func (s *ClientSettingsStore) ListAll(ctx context.Context) ([]ClientSettingsRecord, error) {
	return s.query(ctx, "ORDER BY scope, scope_id")
}

// DeleteAll removes all settings.
func (s *ClientSettingsStore) DeleteAll(ctx context.Context) error {
	_, err := s.exec(ctx, "DELETE FROM client_settings")
	return err
}

// WebSearchConfigStore stores the configuration of web search.
type WebSearchConfigStore struct{ *database }

// Get returns the configuration. Its Backend is not validated.
func (s *WebSearchConfigStore) Get(ctx context.Context) (contracts.WebSearchConfig, error) {
	configs, err := queryAll(ctx, s.database, func(scan scanFunc) (contracts.WebSearchConfig, error) {
		var config contracts.WebSearchConfig
		var enabled int64
		search := &config.PassthroughOpenAISearch
		err := scan(&config.Backend, &config.TavilyAPIKey, &config.MicrosoftWebIQAPIKey, &config.JinaAPIKey,
			&enabled, &search.UpstreamID, &search.Model)
		search.Enabled = enabled == 1
		return config, err
	}, `SELECT backend, tavily_api_key, microsoft_web_iq_api_key, jina_api_key,
			passthrough_openai_search, alpha_search_upstream_id, alpha_search_model
		FROM search_config WHERE id = 1`)
	if err == nil && len(configs) == 0 {
		err = errors.New("search_config singleton row missing")
	}
	return first(configs, err)
}

// Save replaces the configuration.
func (s *WebSearchConfigStore) Save(ctx context.Context, config contracts.WebSearchConfig) error {
	search := config.PassthroughOpenAISearch
	_, err := s.exec(ctx, `INSERT INTO search_config (id, backend, tavily_api_key, microsoft_web_iq_api_key, jina_api_key,
			passthrough_openai_search, alpha_search_upstream_id, alpha_search_model, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, `+sqlNow+`)
		ON CONFLICT (id) DO UPDATE SET backend = excluded.backend, tavily_api_key = excluded.tavily_api_key,
			microsoft_web_iq_api_key = excluded.microsoft_web_iq_api_key, jina_api_key = excluded.jina_api_key,
			passthrough_openai_search = excluded.passthrough_openai_search,
			alpha_search_upstream_id = excluded.alpha_search_upstream_id,
			alpha_search_model = excluded.alpha_search_model, updated_at = excluded.updated_at`,
		config.Backend, config.TavilyAPIKey, config.MicrosoftWebIQAPIKey, config.JinaAPIKey,
		search.Enabled, search.UpstreamID, search.Model)
	return err
}
