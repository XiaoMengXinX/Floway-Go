//go:build embed_web

package web

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"time"
)

//go:embed all:app/dist/client
var client embed.FS

//go:embed release.json
var release []byte

func Client() (fs.FS, time.Time, error) {
	var meta struct{ Modified time.Time }
	if err := json.Unmarshal(release, &meta); err != nil {
		return nil, time.Time{}, err
	}
	if meta.Modified.IsZero() {
		return nil, time.Time{}, errors.New("web/release.json: missing modified")
	}
	files, err := fs.Sub(client, "app/dist/client")
	return files, meta.Modified, err
}
