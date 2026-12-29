//go:build !embed_web

package web

import (
	"io/fs"
	"time"
)

func Client() (fs.FS, time.Time, error) { return nil, time.Time{}, nil }
