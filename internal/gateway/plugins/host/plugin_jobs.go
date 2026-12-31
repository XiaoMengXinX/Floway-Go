package host

import (
	"context"
	"errors"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
)

func RunScheduledJob(signal context.Context, handler *Function, id string, location *string, db plugins.Repository, files plugins.FileStore) error {
	var loc any
	if location != nil {
		loc = *location
	}
	storage := func(kind string) plugins.PluginStorage {
		return plugins.PluginStorage{Kind: kind, PluginID: id, DB: db.Native, Files: files, Active: func() bool { return true }}
	}
	// The timeout aborts the signal while the JS promise and its lease remain live.
	result, err := handler.realm.run(context.WithoutCancel(signal), "pluginJob", handler, id, signalBinding(signal), loc, storage("kv"), storage("files"))
	if result == true {
		return context.Cause(signal)
	}
	if message, ok := result.(string); ok {
		return errors.New(message)
	}
	return err
}

const pluginJobActions = `
 pluginJob:async(handler,pluginId,binding,runtimeLocation,kv,files)=>{
  const signal=watchSignal(binding);
  try{
   await handler({pluginId,signal,runtimeLocation,kv,files});
   return false
  }catch(e){
   if(signal.aborted&&e===signal.reason)return true;
   if(e instanceof Error)throw e;
   return String(e)
  }
 },
`
