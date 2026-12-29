package geminigeneratecontent

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

const (
	maxImages          = 4
	maxImageCandidates = 8
	imageMaxBytes      = int64(10 << 20)
	imageTimeout       = 10 * time.Second
	imageMaxEdge       = 768.0
)

var supportedMedia = map[string]bool{"image/jpeg": true, "image/png": true, "image/gif": true, "image/webp": true}

func mediaType(value *string) string {
	if value == nil {
		return ""
	}
	typ, _, _ := strings.Cut(*value, ";")
	return strings.ToLower(j.Trim(typ))
}
func (r *toolRunner) thumbnail(ctx context.Context, url string) (string, error) {
	result, err := r.fetch()(ctx, url)
	if ctx.Err() != nil {
		return "", context.Cause(ctx)
	}
	if err != nil || result.Type != "success" {
		return "", nil
	}
	var target *platform.ImageSize
	if size, ok := platform.DetectImageSize(result.Data); ok {
		target = new(platform.FitWithin(size, platform.SizeLimits{MaxLongEdge: new(imageMaxEdge)}))
	} else if !supportedMedia[mediaType(result.MediaType)] {
		return "", nil
	}
	b, err := r.images.CompressToWebP(ctx, result.Data, target)
	if ctx.Err() != nil {
		return "", context.Cause(ctx)
	}
	if err != nil {
		return "", nil
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

type imageCandidate struct {
	query string
	rank  int
	image object
}

func (r *toolRunner) imageResults(ctx context.Context, queries *j.Array, data []object, chunks *j.Array) (object, *j.Array, error) {
	failures := j.NewArray()
	depth := 0
	for i, d := range data {
		if str(d, "type") == "error" {
			msg, ok := d.String("message")
			if !ok {
				msg = "Image search failed (" + str(d, "errorCode") + ")."
			}
			failures.Append(j.NewObject(j.M("query", queries.At(i)), j.M("error", msg)))
		}
		depth = max(depth, arr(d, "images").Len())
	}
	var candidates []imageCandidate
	seen := map[string]bool{}
ranks:
	for rank := range depth {
		for i, d := range data {
			a := arr(d, "images")
			if rank >= a.Len() {
				continue
			}
			item := as(a.At(rank))
			url := str(item, "imageUrl")
			if seen[url] {
				continue
			}
			seen[url] = true
			candidates = append(candidates, imageCandidate{queries.At(i).(string), rank + 1, item})
			if len(candidates) == maxImageCandidates {
				break ranks
			}
		}
	}
	thumbs, err := parallel(ctx, len(candidates), func(ctx context.Context, i int) (string, error) {
		return r.thumbnail(ctx, str(candidates[i].image, "imageUrl"))
	})
	if err != nil {
		return nil, nil, err
	}
	anyData := false
	for _, s := range thumbs {
		if s != "" {
			anyData = true
			break
		}
	}
	retrieved, parts := j.NewArray(), j.NewArray()
	for i, cand := range candidates {
		if anyData && thumbs[i] == "" {
			continue
		}
		image := cand.image
		chunk := j.NewObject(j.M("imageUri", image.Field("imageUrl")), j.M("sourceUri", image.Field("sourceUrl")), j.M("domain", image.Field("domain")), j.M("title", image.Field("title")))
		chunks.Append(j.NewObject(j.M("image", chunk)))
		entry := j.NewObject(j.M("query", cand.query), j.M("rank", j.Int(int64(cand.rank))), j.M("image_url", image.Field("imageUrl")))
		if thumbs[i] != "" {
			name := fmt.Sprintf("image_%d.webp", parts.Len())
			data := j.NewObject(j.M("mimeType", "image/webp"), j.M("data", thumbs[i]), j.M("displayName", name))
			parts.Append(j.NewObject(j.M("inlineData", data)))
			entry.Set("filename", name)
		}
		entry.Set("landing_page_url", image.Field("sourceUrl"))
		entry.Set("scene_description", image.Field("description"))
		entry.Set("source_title", image.Field("title"))
		retrieved.Append(entry)
		if retrieved.Len() == maxImages {
			break
		}
	}
	response := j.NewObject(j.M("retrieved_images", retrieved))
	if failures.Len() > 0 {
		response.Set("errors", failures)
	}
	return response, parts, nil
}
