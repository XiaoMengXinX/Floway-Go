// Package repo is the gateway's persistence layer on SQLite.
//
// [New] returns one store for each aggregate. The stores are independent, so a
// consumer declares an interface with the methods it needs and is given the
// stores that have them.
//
// Statements use autocommit unless grouped in a batch. Constraint violations
// are [*sqldb.Error] values with SQLite's message.
package repo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"io"
	"sync/atomic"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

// Repo holds the stores of one database.
type Repo struct {
	*database

	WebSearchUsage           *WebSearchUsageStore
	Performance              *PerformanceStore
	Usage                    *UsageStore
	UpstreamResponsesState   *UpstreamResponsesStateStore
	OpenAIResponsesSnapshots *OpenAIResponsesSnapshotStore
	OpenAIResponsesItems     *OpenAIResponsesItemStore
	SpilledFiles             *SpilledFileStore
	ExpirationSweeps         *ExpirationSweepStore
	Passkeys                 *PasskeyStore
	PasskeyChallenges        *PasskeyChallengeStore
	SingleSignOn             *SingleSignOnStore
	ExternalIdentities       *ExternalIdentityStore
	Users                    *UserStore
	UserPreferences          *UserPreferencesStore
	Groups                   *GroupStore
	AccessRecords            *AccessRecordStore
	Sessions                 *SessionStore
	APIKeys                  *APIKeyStore
	SiteSettings             *SiteSettingsStore
	ClientSettings           *ClientSettingsStore
	WebSearchConfig          *WebSearchConfigStore
	Proxies                  *ProxyStore
	ProxyBackoffs            *ProxyBackoffStore
	ModelAliases             *ModelAliasStore
	ScheduledMaintenance     *ScheduledMaintenanceStore
	AgentSetup               *AgentSetupStore
	Plugins                  *PluginStore
	PluginStorage            *PluginStorageStore
	PluginScheduledJobs      *PluginScheduledJobsStore
	Upstreams                *UpstreamStore
	UpstreamModels           *UpstreamModelStore
	UpstreamMetrics          *UpstreamMetricStore
}

// LoadAPIKeyAuth reads the user even for a disabled key. Settings apply only
// when both records exist and the key is enabled.
func (r *Repo) LoadAPIKeyAuth(ctx context.Context, rawKey string) (key *APIKey, user *User, layers ClientSettingsLayers, err error) {
	var q queryer = r.db
	// Before callbacks can re-enter the single-connection pool between reads.
	if r.beforeOperation == nil {
		conn, e := r.db.Conn(ctx)
		if e != nil {
			return nil, nil, layers, sqldb.AsError(e)
		}
		defer conn.Close()
		q = conn
	}
	key, err = r.APIKeys.findByRawKey(ctx, q, rawKey)
	if err != nil || key == nil {
		return
	}
	user, err = r.Users.getByID(ctx, q, key.UserID)
	if err != nil || user == nil || !key.Enabled {
		return
	}
	layers, err = r.ClientSettings.getEffectiveLayers(ctx, q, user.ID, key.ID)
	return
}

// Options replaces what a [Repo] depends on besides its database.
type Options struct {
	FileStore platform.FileStore // default: platform.GetFileStore when needed
	Now       func() time.Time   // default: time.Now
	Random    io.Reader          // default: crypto/rand.Reader
	// Before may interrupt selected operations before their first database access.
	Before func(context.Context, string) error
}

// New returns the stores of a migrated database opened by [sqldb.Open]. It does
// not access the database.
func New(db *sql.DB, options Options) *Repo {
	d := &database{db: db, now: options.Now, random: options.Random, beforeOperation: options.Before}
	if d.now == nil {
		d.now = time.Now
	}
	if d.random == nil {
		d.random = rand.Reader
	}
	return &Repo{
		database:                 d,
		WebSearchUsage:           &WebSearchUsageStore{d},
		Performance:              &PerformanceStore{d},
		Usage:                    &UsageStore{d},
		UpstreamResponsesState:   &UpstreamResponsesStateStore{d},
		OpenAIResponsesSnapshots: &OpenAIResponsesSnapshotStore{responsesTable{d, "responses_snapshots"}},
		OpenAIResponsesItems:     &OpenAIResponsesItemStore{responsesTable: responsesTable{d, "responses_items"}, files: options.FileStore},
		SpilledFiles:             &SpilledFileStore{d},
		ExpirationSweeps:         &ExpirationSweepStore{d},
		Passkeys:                 &PasskeyStore{d},
		PasskeyChallenges:        &PasskeyChallengeStore{d},
		SingleSignOn:             &SingleSignOnStore{d},
		ExternalIdentities:       &ExternalIdentityStore{d},
		Users:                    &UserStore{d},
		UserPreferences:          &UserPreferencesStore{d},
		Groups:                   &GroupStore{d},
		AccessRecords:            &AccessRecordStore{d},
		Sessions:                 &SessionStore{d},
		APIKeys:                  &APIKeyStore{d},
		SiteSettings:             &SiteSettingsStore{d},
		ClientSettings:           &ClientSettingsStore{d},
		WebSearchConfig:          &WebSearchConfigStore{d},
		Proxies:                  &ProxyStore{d},
		ProxyBackoffs:            &ProxyBackoffStore{d},
		ModelAliases:             &ModelAliasStore{d},
		ScheduledMaintenance:     &ScheduledMaintenanceStore{d},
		AgentSetup:               &AgentSetupStore{d},
		Plugins:                  &PluginStore{d},
		PluginStorage:            &PluginStorageStore{d},
		PluginScheduledJobs:      &PluginScheduledJobsStore{d},
		Upstreams:                &UpstreamStore{d},
		UpstreamModels:           &UpstreamModelStore{d},
		UpstreamMetrics:          &UpstreamMetricStore{d},
	}
}

// Membership is a user in a group.
type Membership struct {
	GroupID   int64
	UserID    int64
	CreatedAt string
}

// UserDirectory is a consistent view of the users and groups that are not
// deleted. Memberships refer only to these.
type UserDirectory struct {
	Users       []*User
	Groups      []*Group
	Memberships []Membership
}

// ReadUserDirectory returns all three in the order of their ids.
func (r *Repo) ReadUserDirectory(ctx context.Context) (*UserDirectory, error) {
	directory := &UserDirectory{Users: []*User{}, Groups: []*Group{}, Memberships: []Membership{}}
	_, err := queryAll(ctx, r.database, func(scan scanFunc) (struct{}, error) {
		var part, isAdminOrHue int64
		var id, memberID int64
		var name, email, passwordHash *string
		var createdAt string
		err := scan(&part, &id, &memberID, &name, &email, &passwordHash, &isAdminOrHue, &createdAt)
		if err != nil {
			return struct{}{}, err
		}
		switch part {
		case 0:
			directory.Users = append(directory.Users, &User{ID: id, Username: *name, Email: email, PasswordHash: passwordHash, IsAdmin: isAdminOrHue == 1, CreatedAt: createdAt})
		case 1:
			directory.Groups = append(directory.Groups, &Group{ID: id, Name: *name, Hue: isAdminOrHue, CreatedAt: createdAt})
		case 2:
			directory.Memberships = append(directory.Memberships, Membership{id, memberID, createdAt})
		}
		return struct{}{}, nil
	}, `SELECT 0 AS part, id, 0 AS member_id, username, email, password_hash, is_admin, created_at FROM users WHERE deleted_at IS NULL
		UNION ALL SELECT 1, id, 0, name, NULL, NULL, hue, created_at FROM groups WHERE deleted_at IS NULL
		UNION ALL SELECT 2, group_id, user_id, NULL, NULL, NULL, 0, group_members.created_at FROM group_members
			JOIN groups ON groups.id = group_id AND groups.deleted_at IS NULL
			JOIN users ON users.id = user_id AND users.deleted_at IS NULL
		ORDER BY part, id, member_id`)
	if err != nil {
		return nil, err
	}
	return directory, nil
}

var current atomic.Pointer[Repo]

// Init sets the process-wide repo.
func Init(repo *Repo) { current.Store(repo) }

// Get returns the repo set by [Init].
func Get() (*Repo, error) {
	repo := current.Load()
	if repo == nil {
		return nil, errors.New("Repo not initialized — call initRepo() first")
	}
	return repo, nil
}
