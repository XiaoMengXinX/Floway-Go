package host

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"runtime"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// A plugin-constructed SqlRepo runs the same stores against its own SqlDatabase.
// Pass the JS adapter with each call so the pool cannot keep its realm alive.
type sqlAdapterKey struct{}

func newSQLRepo(_ context.Context, a []any) (any, error) {
	pool := sql.OpenDB(pluginSQL{})
	db := repo.New(pool, repo.Options{FileStore: repoFiles{jsBlobStore{asObject(a[1])}}})
	runtime.AddCleanup(db, func(pool *sql.DB) { pool.Close() }, pool)
	instance := repoInstance(db)
	bind := func(store string, methods *jsonx.Object) {
		for k, v := range methods.All() {
			if fn, ok := v.(asyncCallback); ok {
				defaultAdapter := a[0]
				if store == "scheduledMaintenance" {
					defaultAdapter = asObject(a[2]).Field(k)
				}
				atomic := store == "" && k == "restoreUsers" || store == "groups" && k == "restore" ||
					store == "externalIdentities" && k == "provisionUser"
				methods.Set(k, asyncCallback(func(ctx context.Context, args []any) (any, error) {
					defer runtime.KeepAlive(db)
					adapter := defaultAdapter
					if atomic {
						// requireBatch captures the adapter before dispatching to Go.
						adapter = args[1]
						args = args[:1]
					}
					return fn(context.WithValue(ctx, sqlAdapterKey{}, adapter), args)
				}))
			}
		}
	}
	bind("", instance)
	for name, v := range obj(instance, "stores").All() {
		bind(name, v.(repoStore).methods)
	}
	return instance, nil
}

type pluginSQL struct{}

func (d pluginSQL) Driver() driver.Driver                        { return d }
func (d pluginSQL) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d pluginSQL) Open(string) (driver.Conn, error)             { return d, nil }
func (pluginSQL) Close() error                                   { return nil }
func (pluginSQL) Prepare(query string) (driver.Stmt, error)      { return pluginStatement(query), nil }
func (pluginSQL) Begin() (driver.Tx, error)                      { return nil, driver.ErrSkip }

func (pluginSQL) Batch(ctx context.Context, statements []repo.Statement) ([]jsonx.Value, error) {
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	batch := make([]any, len(statements))
	for i, s := range statements {
		batch[i] = []any{s.SQL, s.Args}
	}
	value, err := Call(ctx, ctx.Value(sqlAdapterKey{}), nil, "batch", batch)
	if err != nil {
		return nil, err
	}
	run, sequential := value.(*Function)
	if !sequential {
		return asArray(value).Items(), nil
	}
	// The adapter prepared every statement before returning the sequential runner.
	changes := make([]jsonx.Value, len(statements))
	for i := range statements {
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		changes[i], err = Call(ctx, run, nil, i)
		if err != nil {
			return nil, err
		}
	}
	return changes, nil
}

type pluginResult struct{ changes any }

func (pluginResult) LastInsertId() (int64, error) { return driver.ResultNoRows.LastInsertId() }
func (r pluginResult) RowsAffected() (int64, error) {
	n, ok := jsonx.ReadSafeInteger(r.changes)
	if !ok {
		return 0, repo.ErrMissingChanges
	}
	return n, nil
}

// Scope the companion query to this adapter. Nested repo calls inherit the
// context but install their own adapter.
type pairedAdapter struct {
	adapter any
	second  string
}

func (pluginSQL) QueryPair(ctx context.Context, db *sql.DB, first, second string, args ...any) (*sql.Rows, error) {
	pair := pairedAdapter{ctx.Value(sqlAdapterKey{}), second}
	return db.QueryContext(context.WithValue(ctx, sqlAdapterKey{}, pair), first, args...)
}

type pluginStatement string

func (pluginStatement) Close() error                               { return nil }
func (pluginStatement) NumInput() int                              { return -1 }
func (pluginStatement) Exec([]driver.Value) (driver.Result, error) { return nil, driver.ErrSkip }
func (pluginStatement) Query([]driver.Value) (driver.Rows, error)  { return nil, driver.ErrSkip }

func pluginArgs(args []driver.NamedValue) []any {
	values := make([]any, len(args))
	for i, arg := range args {
		values[i] = arg.Value
	}
	return values
}

func (s pluginStatement) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	changes, err := Call(ctx, ctx.Value(sqlAdapterKey{}), nil, "run", string(s), pluginArgs(args))
	return pluginResult{changes}, err
}

func (s pluginStatement) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	adapter := ctx.Value(sqlAdapterKey{})
	pair, ok := adapter.(pairedAdapter)
	if !ok {
		result, err := Call(ctx, adapter, nil, "all", string(s), pluginArgs(args))
		if err != nil {
			return nil, err
		}
		return newPluginRows(ctx, string(s), result)
	}
	result, err := Call(ctx, pair.adapter, nil, "pair", []string{string(s), pair.second}, pluginArgs(args))
	if err != nil {
		return nil, err
	}
	sets := asArray(result)
	rows, err := newPluginRows(ctx, string(s), sets.At(0))
	if err != nil {
		return nil, err
	}
	rows.next, err = newPluginRows(ctx, pair.second, sets.At(1))
	return rows, err
}

func newPluginRows(ctx context.Context, query string, result any) (*pluginRows, error) {
	rows := &pluginRows{rows: asArray(result)}
	if rows.rows.Len() > 0 {
		columns, err := repositoryColumns(ctx, query)
		if err != nil {
			return nil, err
		}
		rows.columns = columns
	}
	return rows, nil
}

type pluginRows struct {
	rows    *jsonx.Array
	columns []string
	index   int
	next    *pluginRows
}

func (r *pluginRows) HasNextResultSet() bool { return r.next != nil }
func (r *pluginRows) NextResultSet() error {
	if r.next == nil {
		return io.EOF
	}
	*r = *r.next
	return nil
}

func (r *pluginRows) Columns() []string { return r.columns }
func (r *pluginRows) Close() error      { return nil }
func (r *pluginRows) Next(dst []driver.Value) error {
	if r.index == r.rows.Len() {
		return io.EOF
	}
	row := asObject(r.rows.At(r.index))
	r.index++
	for i, name := range r.columns {
		value := row.Field(name)
		if n, ok := value.(jsonx.Number); ok {
			if integer, ok := n.SafeInteger(); ok {
				value = integer
			} else {
				value = n.Float64()
			}
		}
		dst[i] = value
	}
	return nil
}

type repoFiles struct{ jsBlobStore }

type repoFileReader struct {
	fileUpload
	close *Function
}

func (r *repoFileReader) Close() error {
	_, err := Call(context.WithoutCancel(r.ctx), r.close, nil)
	return err
}

func (s repoFiles) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	v, err := method(ctx, s.object, "getStream", key)
	if err != nil || v == nil {
		return nil, err
	}
	reader := asObject(v)
	return &repoFileReader{fileUpload{ctx: ctx, pull: reader.Field("read").(*Function)}, reader.Field("close").(*Function)}, nil
}

func (s repoFiles) Put(ctx context.Context, key string, data []byte) error {
	_, err := method(ctx, s.object, "put", key, data)
	return err
}
func (s repoFiles) PutStream(ctx context.Context, key string, body io.Reader) error {
	reader := streamReader(ctx, io.NopCloser(body))
	defer reader.Field("cancel").(asyncCallback)(ctx, nil)
	_, err := method(ctx, s.object, "putStream", key, reader)
	return err
}
func (s repoFiles) DeleteKeys(ctx context.Context, keys []string) error {
	_, err := method(ctx, s.object, "deleteKeys", keys)
	return err
}

const repoSQLSource = `
function pluginRepoBindings(db,files){
 const adapter=sqlAdapter(db);
 // Preserve JS values that cannot cross database/sql's int64 RowsAffected boundary.
 const maintenance=action=>async(...args)=>{
  const changes=await adapter(...args);
  if(!Number.isSafeInteger(changes))throw new Error("Scheduled maintenance "+action+" reported an invalid change count: "+changes);
  return changes
 };
 const bindings=gw.sqlRepo(adapter,repoFilesAdapter(files),{
  tryClaim:maintenance("claim"),renew:maintenance("renewal"),release:maintenance("release")
 });
 function requireBatch(target,name,label){
  const invoke=target[name];
  target[name]=async input=>{
   if(name==="restore"&&input.length===0)return;
   const batch=db.batch;
   if(!batch)throw new Error(label+" requires atomic SQL batch support");
   return invoke(input,sqlAdapter(db,batch))
  }
 }
 requireBatch(bindings,"restoreUsers","restoreUsers");
 requireBatch(Object.getPrototypeOf(bindings.stores.groups),"restore","groups.restore");
 requireBatch(Object.getPrototypeOf(bindings.stores.externalIdentities),"provisionUser","externalIdentities.provisionUser");
 return bindings
}
function sqlAdapter(db,requiredBatch){
 function prepare(sql,args){
  const statement=db.prepare(sql);
  return args.length?statement.bind(...args):statement
 }
 return async(op,sql,args)=>{
  if(op==="batch"){
   const batch=requiredBatch??db.batch;
   const statements=sql.map(([query,params])=>prepare(query,params));
   if(!batch)return async i=>(await statements[i].run()).meta?.changes;
   const results=await Reflect.apply(batch,db,[statements]);
   return sql.map((_,i)=>results[i]?.meta?.changes)
  }
  if(op==="pair"){
   // A synchronous throw stops dispatch. A rejected promise still starts both reads.
   const sets=await Promise.all(sql.map(query=>prepare(query,args).all()));
   return sets.map(set=>set.results)
  }
  const bound=prepare(sql,args);
  if(op==="run")return (await bound.run()).meta?.changes;
  return (await bound.all()).results
 }
}
function repoFilesAdapter(files){
 const get=()=>files??PF.getFileStore();
 return {
  get:(...args)=>get().get(...args),
  async getStream(key){
   const stream=await get().getStream(key);
   if(stream==null)return null;
   const it=iterateReadableStream(stream);
   return {async read(){
    const {done,value}=await it.next();
    if(done)return null;
    if(!(value instanceof Uint8Array))throw new TypeError("File store stream must yield Uint8Array chunks");
    return value
   },close:()=>it.return()}
  },
  put:(...args)=>get().put(...args),
  putStream:(key,reader)=>get().putStream(key,readBody(reader)),
  deleteKeys:keys=>get().deleteKeys(keys)
 }
}
`
