package decision

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

type imagePart struct {
	data []byte
	lazy *common.LazyFileContent
	used bool
}

func detectImageFormat(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "png"
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return "jpeg"
	}
	return ""
}

func readMultipartRequest(ctx context.Context, part common.HTTPMultipartPart, store jsonx.BlobStore) (*jsonx.Object, error) {
	if part.ContentType != nil && !common.IsJSONMediaType(*part.ContentType) {
		return nil, errors.New(`System One multipart "request" part must have content type application/json`)
	}
	text := part.Value
	if file := part.File; file != nil {
		data := file.Bytes
		if file.IsLazy() {
			var err error
			data, err = jsonx.ReadLazyBase64Bytes(ctx, file.Lazy.Base64, store)
			if err != nil {
				return nil, err
			}
		}
		decoded, err := jsonx.DecodeUTF8(data)
		if err != nil {
			return nil, errors.New(`System One multipart "request" part must be valid UTF-8 JSON`)
		}
		text = strings.TrimPrefix(decoded, "\ufeff")
	}
	value, err := jsonx.Parse(text)
	if err != nil {
		return nil, errors.New(`System One multipart "request" part must be valid JSON`)
	}
	body, ok := value.(*jsonx.Object)
	if !ok {
		return nil, errors.New("Decision request body must be an object")
	}
	return body, nil
}

func readMultipartImage(part common.HTTPMultipartPart) (*imagePart, error) {
	if part.ContentType != nil {
		switch common.MediaTypeEssence(*part.ContentType) {
		case "image/png", "image/jpeg", "image/jpg", "application/octet-stream":
		default:
			return nil, fmt.Errorf("System One multipart part %s has unsupported content type %s", jsonx.Quote(part.Name), jsonx.Quote(*part.ContentType))
		}
	}
	if part.File == nil {
		return &imagePart{data: []byte(jsonx.ToWellFormed(part.Value))}, nil
	}
	return &imagePart{data: part.File.Bytes, lazy: part.File.Lazy}, nil
}

func resolveAsset(ctx context.Context, key string, obj *jsonx.Object, files map[string]*imagePart, store jsonx.BlobStore) (*jsonx.Object, error) {
	name, _ := obj.String("part")
	if name == "" {
		return nil, fmt.Errorf("assets.%s.part must be a non-empty string", key)
	}
	switch obj.Field("format") {
	case jsonx.Undefined, "png", "jpg", "jpeg":
	default:
		return nil, fmt.Errorf("assets.%s.format must be one of png, jpg, jpeg", key)
	}
	file := files[name]
	if file == nil {
		return nil, fmt.Errorf("assets.%s references missing multipart part %s", key, jsonx.Quote(name))
	}
	if file.used {
		return nil, fmt.Errorf("System One multipart part %s is referenced by more than one asset", jsonx.Quote(name))
	}
	prefix := file.data
	if file.lazy != nil {
		var err error
		prefix, err = jsonx.ReadLazyBase64PrefixBytes(ctx, file.lazy.Base64, store, 8)
		if err != nil {
			return nil, err
		}
	}
	format := detectImageFormat(prefix)
	if format == "" {
		return nil, fmt.Errorf("System One multipart part %s must be a PNG or JPEG image", jsonx.Quote(name))
	}
	file.used = true
	var data jsonx.Value
	if file.lazy != nil {
		data = file.lazy.Base64
	} else {
		data = base64.StdEncoding.EncodeToString(file.data)
	}
	return jsonx.NewObject(jsonx.M("type", "image"), jsonx.M("format", format), jsonx.M("data_base64", data)), nil
}

func ParseSystemOneMultipartRequest(parts []common.HTTPMultipartPart) (string, *Request, error) {
	return ParseSystemOneMultipartRequestWithStore(context.Background(), parts, nil)
}

func ParseSystemOneMultipartRequestWithStore(ctx context.Context, parts []common.HTTPMultipartPart, store jsonx.BlobStore) (string, *Request, error) {
	if len(parts) == 0 {
		return "", nil, errors.New(`System One multipart request must include a first part named "request"`)
	}
	if parts[0].Name != "request" {
		return "", nil, errors.New(`System One multipart request first part must be named "request"`)
	}
	body, err := readMultipartRequest(ctx, parts[0], store)
	if err != nil {
		return "", nil, err
	}
	files := make(map[string]*imagePart)
	for i, p := range parts[1:] {
		switch p.Name {
		case "":
			return "", nil, fmt.Errorf("System One multipart image part %d must have a non-empty name", i+1)
		case "request":
			return "", nil, errors.New(`System One multipart part name "request" is reserved for the first part`)
		}
		if files[p.Name] != nil {
			return "", nil, fmt.Errorf("System One multipart part name %s is duplicated", jsonx.Quote(p.Name))
		}
		image, err := readMultipartImage(p)
		if err != nil {
			return "", nil, err
		}
		files[p.Name] = image
	}
	assets, err := validateAssets(body, func(key string, obj *jsonx.Object) (*jsonx.Object, error) {
		return resolveAsset(ctx, key, obj, files, store)
	})
	if err != nil {
		return "", nil, err
	}
	for _, p := range parts[1:] {
		if !files[p.Name].used {
			return "", nil, fmt.Errorf("System One multipart part %s is not referenced by any asset", jsonx.Quote(p.Name))
		}
	}
	if assets != nil {
		body.Set("assets", assets)
	}
	return ParseRequest(systemOne, body)
}
