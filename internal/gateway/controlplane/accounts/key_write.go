package accounts

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const generatedKeyRetries = 5

type keyWriteError struct {
	status  int
	message string
}

func (e *keyWriteError) Error() string { return e.message }

func writeFailure(w http.ResponseWriter, r *http.Request, err error) error {
	var failure *keyWriteError
	if errors.As(err, &failure) {
		return gwruntime.WriteError(w, r, failure.status, failure.message)
	}
	return err
}

func duplicateKeyError() error {
	return &keyWriteError{409, "An API key with that raw key already exists."}
}

func normalizeCustomKey(value j.Value) (string, error) {
	text, _ := value.(string)
	key := j.Trim(text)
	if key == "" {
		return "", &keyWriteError{400, "custom_key is required when key_source is custom"}
	}
	if j.UTF16Len(key) > contracts.CustomAPIKeyMaxLength {
		return "", &keyWriteError{400, fmt.Sprintf("custom_key must be at most %d characters", contracts.CustomAPIKeyMaxLength)}
	}
	return key, nil
}

var rawKeyUnique = regexp.MustCompile(`(?i)UNIQUE constraint failed: api_keys\.key(?:\b|$)`)

func isRawKeyUniqueConstraint(err error) bool {
	return err != nil && rawKeyUnique.MatchString(err.Error())
}

func (d Deps) serverSecret() (string, error) {
	if d.Random == nil {
		return repo.GenerateServerSecret(), nil
	}
	var data [32]byte
	if err := d.Random(data[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(data[:]), nil
}

func (d Deps) findAnyByRawKey(ctx context.Context, rawKey string) (*repo.APIKey, error) {
	keys, err := d.Repo.APIKeys.ListIncludingDeleted(ctx)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if key.Key == rawKey {
			return key, nil
		}
	}
	return nil, nil
}

func (d Deps) saveGeneratedKey(ctx context.Context, key repo.APIKey) (*repo.APIKey, error) {
	for range generatedKeyRetries {
		key.Key = d.Token()
		found, err := d.findAnyByRawKey(ctx, key.Key)
		if err != nil {
			return nil, err
		}
		if found != nil {
			continue
		}
		err = d.Repo.APIKeys.Save(ctx, &key)
		if isRawKeyUniqueConstraint(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return &key, nil
	}
	return nil, &keyWriteError{500, "Could not generate a unique API key; try again."}
}

func (d Deps) saveCustomKey(ctx context.Context, key repo.APIKey, rawKey string) (*repo.APIKey, error) {
	existing, err := d.findAnyByRawKey(ctx, rawKey)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.ID != key.ID {
		return nil, duplicateKeyError()
	}
	key.Key = rawKey
	err = d.Repo.APIKeys.Save(ctx, &key)
	if isRawKeyUniqueConstraint(err) {
		return nil, duplicateKeyError()
	}
	if err != nil {
		return nil, err
	}
	return &key, nil
}

func (d Deps) writeKeyForRequest(ctx context.Context, key repo.APIKey, body *j.Object) (*repo.APIKey, error) {
	if body.Field("key_source") == "custom" {
		raw, err := normalizeCustomKey(body.Field("custom_key"))
		if err != nil {
			return nil, err
		}
		return d.saveCustomKey(ctx, key, raw)
	}
	if body.Has("custom_key") {
		return nil, &keyWriteError{400, "custom_key is only valid when key_source is custom"}
	}
	return d.saveGeneratedKey(ctx, key)
}
