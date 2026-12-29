package dump

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

type DumpBroker = platform.ChannelBroker[contracts.DumpMetadata]

const DumpDisabledReason = "dump retention disabled"

var (
	registryMu       sync.RWMutex
	registeredStore  DumpStore
	registeredBroker DumpBroker
)

func InitDumpStore(store DumpStore) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registeredStore = store
}
func GetDumpStore() (DumpStore, error) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	if registeredStore == nil {
		return nil, errors.New("DumpStore not initialized — call initDumpStore() first")
	}
	return registeredStore, nil
}
func InitDumpBroker(broker DumpBroker) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registeredBroker = broker
}
func GetDumpBroker() (DumpBroker, error) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	if registeredBroker == nil {
		return nil, errors.New("DumpBroker not initialized — call initDumpBroker() first")
	}
	return registeredBroker, nil
}

func NotifyDisabledBestEffort(ctx context.Context, keyID, where string) {
	notifyDisabled(ctx, keyID, where, func(message, key string, err error) { fmt.Fprintln(os.Stderr, message, key, err) })
}

func notifyDisabled(ctx context.Context, keyID, where string, log func(string, string, error)) {
	broker, err := GetDumpBroker()
	if err == nil {
		err = broker.CloseChannel(ctx, keyID, DumpDisabledReason)
	}
	if err != nil {
		log("[dump] closeChannel failed during "+where, keyID, err)
	}
}
