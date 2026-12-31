package hosts

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

const (
	offloadBodyThreshold = 4 << 20
	inboundPackRoot      = "inbound-packs/v1/"
)

func declaredContentLength(r *http.Request) int64 {
	values := r.Header.Values("Content-Length")
	if len(values) == 0 {
		if r.ContentLength > 1<<53-1 {
			return -1
		}
		return r.ContentLength
	}
	s := jsonx.Trim(strings.Join(values, ", "))
	n, err := strconv.ParseUint(s, 10, 53)
	if err != nil {
		return -1
	}
	return int64(n)
}

type inboundOffload struct {
	stop     func()
	schema   *jsonx.SpillSchema
	bindings *gwruntime.Bindings
	auth     *common.GatewayAuth
	now      func() time.Time
	pack     *platform.PackFileStore
	id       string
	index    int
	stagedAt *int64
	lifetime time.Duration
}

func (o *inboundOffload) enabled(ctx context.Context) (bool, error) {
	settings, err := o.bindings.Repo.SiteSettings.Get(ctx)
	if err != nil {
		return false, err
	}
	if v := settings.OffloadLargeRequestFields; v != nil {
		return *v, nil
	}
	return contracts.DefaultOffloadLargeRequestFields(string(platform.GetRuntimeKind())), nil
}

func (o *inboundOffload) startPack(ctx context.Context) error {
	var err error
	id := uuid.NewString()
	o.id = id
	prefix := virtualRoot + id + "/"
	o.pack, err = platform.NewPackFileStore(o.bindings.FileStore, prefix, func(ctx context.Context) (string, error) {
		keyID := o.auth.APIKey.ID
		key := inboundPackRoot + platform.SHA256Hex([]byte(keyID)) + "/" + id + ".pack"
		lifetime := o.lifetime
		if lifetime == 0 {
			lifetime = time.Hour
		}
		at := common.RequestTime(o.now).UnixMilli()
		if err := o.bindings.Repo.SpilledFiles.StageInboundPack(ctx, key, keyID, id, at+lifetime.Milliseconds()); err != nil {
			return "", err
		}
		o.stagedAt = &at
		return key, nil
	})
	return err
}

func (o *inboundOffload) allocateFileKey(enc jsonx.BlobEncoding) (string, error) {
	ext := ".txt"
	if enc == jsonx.BlobBase64Binary {
		ext = ".bin"
	}
	key := virtualRoot + o.id + "/" + strconv.Itoa(o.index) + ext
	o.index++
	return key, nil
}

func (o *inboundOffload) start(ctx context.Context) (*jsonx.SpillParser, error) {
	enabled, err := o.enabled(ctx)
	if err != nil || !enabled {
		return nil, err
	}
	h, err := common.ResponsesContentHasherFor(o.auth)
	if err != nil {
		return nil, err
	}
	if err := o.startPack(ctx); err != nil {
		return nil, err
	}
	return jsonx.NewSpillParser(ctx, jsonx.SpillOptions{Schema: o.schema, Store: o.pack, NewTextHasher: h.NewBlobTextHasher, AllocateFileKey: o.allocateFileKey}), nil
}

func (o *inboundOffload) discard(ctx context.Context, reason error) {
	if o.pack == nil {
		return
	}
	o.pack.Close(reason)
	key := o.pack.PackFileKey()
	o.pack = nil
	if key == "" {
		return
	}
	if err := o.remove(context.WithoutCancel(ctx), key); err != nil {
		fmt.Fprintln(os.Stderr, "[inbound-offload] staged discard failed:", err)
	}
}

func (o *inboundOffload) remove(ctx context.Context, key string) error {
	files := o.bindings.Repo.SpilledFiles
	token := uuid.NewString()
	claimed, err := files.ClaimStagedInboundPack(ctx, token, key, common.RequestTime(o.now).UnixMilli())
	if err != nil || !claimed {
		return err
	}
	if err = o.bindings.FileStore.DeleteKeys(ctx, []string{key}); err != nil {
		return err
	}
	_, err = files.Acknowledge(ctx, token)
	return err
}
