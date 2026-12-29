package server

import (
	"database/sql"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

type nodePlatform struct {
	db       *sql.DB
	bindings gwruntime.Bindings
}

func bootstrapNodePlatform(f platformFactories, lookup func(string) (string, bool)) (*nodePlatform, error) {
	f.env(lookup)
	f.kind(platform.RuntimeNode)
	f.compare(func(a, b []byte) bool { equal, _ := TimingSafeEqual(a, b); return equal })
	external := f.external()
	f.setExternal(external)
	f.fetch(NodeFetch, platform.FetchOptions{ContentDecoders: NodeHTTPContentDecoders})
	f.encoders(NodeHTTPContentEncoders)
	filesDir := platform.EnvOr("FLOWAY_FILES_DIR", "./data/files")
	dbPath := platform.EnvOr("FLOWAY_DB_PATH", "./data/floway.db")
	files, err := f.files(filesDir)
	if err != nil {
		return nil, err
	}
	f.setFiles(files)
	f.dial(NodeSocketDial)
	db, err := f.open(dbPath)
	if err != nil {
		return nil, err
	}
	cache := f.cache(db)
	f.setCache(cache)
	images := f.images(cache)
	store := f.store(db, files)
	f.setStore(store)
	broker := f.broker()
	f.setBroker(broker)
	return &nodePlatform{db: db, bindings: gwruntime.Bindings{
		FileStore: files, ImageProcessor: images, ExternalResourceFetcher: external, DumpStore: store, DumpBroker: broker,
	}}, nil
}

type platformFactories struct {
	env         func(func(string) (string, bool))
	kind        func(platform.RuntimeKind)
	compare     func(func([]byte, []byte) bool)
	external    func() platform.ExternalResourceFetcher
	setExternal func(platform.ExternalResourceFetcher)
	fetch       func(httpx.Fetcher, platform.FetchOptions)
	encoders    func([]platform.ContentEncoder, ...platform.EncodedResponseFactory)
	files       func(string) (*FsFileStore, error)
	setFiles    func(platform.FileStore)
	dial        func(platform.SocketDial)
	open        func(string) (*sql.DB, error)
	cache       func(*sql.DB) *SQLiteImageCacheStore
	setCache    func(platform.ImageCacheStore)
	images      func(platform.ImageCacheStore) platform.ImageProcessor
	store       func(*sql.DB, platform.FileStore, ...dump.FileDumpStoreOptions) *dump.FileDumpStore
	setStore    func(dump.DumpStore)
	broker      func() dump.DumpBroker
	setBroker   func(dump.DumpBroker)
}

func newPlatformFactories() platformFactories {
	return platformFactories{
		env:         platform.InitEnv,
		kind:        platform.InitRuntimeKind,
		compare:     platform.InitTimingSafeEqual,
		external:    NewExternalResourceFetcher,
		setExternal: platform.InitExternalResourceFetcher,
		fetch:       platform.InitFetch,
		encoders:    platform.InitContentEncoders,
		files:       NewFsFileStore,
		setFiles:    platform.InitFileStore,
		dial:        platform.InitSocketDial,
		open:        sqldb.Open,
		cache:       NewSQLiteImageCacheStore,
		setCache:    platform.InitImageCacheStore,
		images:      NewImageProcessor,
		store:       dump.NewFileDumpStore,
		setStore:    dump.InitDumpStore,
		broker:      func() dump.DumpBroker { return NewEventTargetChannelBroker(dump.DumpCodec) },
		setBroker:   dump.InitDumpBroker,
	}
}
