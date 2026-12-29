package platform

import (
	"encoding/hex"
	"errors"
	"fmt"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
)

func checkGunzipError(t *testing.T, data []byte, code, cause string) {
	t.Helper()
	_, err := GunzipBytes(data)
	if err == nil {
		t.Fatal("got no error")
	}
	fetch, ok := errors.AsType[*httpx.FetchError](err)
	if !ok {
		t.Fatalf("got %T (%v), want *httpx.FetchError", err, err)
	}
	if fetch.ErrorName() != "TypeError" || fetch.Message != "" || fetch.Code != code {
		t.Fatalf("got %s %q code %q, want TypeError %q code %q", fetch.ErrorName(), fetch.Message, fetch.Code, "", code)
	}
	zlib, ok := errors.AsType[*httpx.SystemError](fetch.Cause)
	if !ok || zlib.ErrorName() != "Error" || zlib.Message != cause || zlib.Code != code {
		t.Fatalf("got cause %v, want Error %q code %q", fetch.Cause, cause, code)
	}
}

func TestGunzipErrors(t *testing.T) {
	payload := []byte("hello gzip payload")
	full := GzipBytes(payload)
	if got, err := GunzipBytes(full); err != nil || string(got) != string(payload) {
		t.Fatalf("got %q, %v", got, err)
	}
	checkGunzipError(t, full[:len(full)-8], "Z_BUF_ERROR", "unexpected end of file")
	checkGunzipError(t, full[:len(full)-12], "Z_BUF_ERROR", "unexpected end of file")
	checkGunzipError(t, nil, "Z_BUF_ERROR", "unexpected end of file")

	badCRC := append([]byte(nil), full...)
	badCRC[len(badCRC)-8] ^= 0xff
	checkGunzipError(t, badCRC, "Z_DATA_ERROR", "incorrect data check")

	badLength := append([]byte(nil), full...)
	badLength[len(badLength)-1] ^= 0xff
	checkGunzipError(t, badLength, "Z_DATA_ERROR", "incorrect length check")

	for _, test := range []struct {
		name  string
		at    int
		value byte
		cause string
	}{
		{"magic", 0, 0, "incorrect header check"},
		{"method", 2, 9, "unknown compression method"},
		{"flags", 3, 0xff, "unknown header flags set"},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := append([]byte(nil), full...)
			data[test.at] = test.value
			checkGunzipError(t, data, "Z_DATA_ERROR", test.cause)
		})
	}

	trailing := append(append([]byte(nil), full...), "junk"...)
	_, err := GunzipBytes(trailing)
	if err == nil {
		t.Fatal("trailing junk: got no error")
	}
	fetch, ok := errors.AsType[*httpx.FetchError](err)
	if !ok || fetch.Message != "Trailing junk found after the end of the compressed stream" ||
		fetch.Code != "ERR_TRAILING_JUNK_AFTER_STREAM_END" || fetch.Cause != nil {
		t.Fatalf("trailing junk: got %v", err)
	}
}

func TestGzipBytesMatchesReference(t *testing.T) {
	got := GzipBytes([]byte("hello world hello world"))
	want := "1f8b0800000000000013cb48cdc9c95728cf2fca4951c840b0013bcee2ea17000000"
	if hex.EncodeToString(got) != want {
		t.Fatalf("got %x, want %s", got, want)
	}
}

func TestEncodedResponseNullBodyStatus(t *testing.T) {
	for _, status := range []int{204, 205, 304} {
		r, err := CreateEncodedResponse([]byte("abc"), httpx.Response{Status: status})
		if r != nil || err == nil || err.Error() != fmt.Sprintf("Response constructor: Invalid response status code %d", status) {
			t.Fatalf("status=%d response=%v err=%v", status, r, err)
		}
	}
}

func TestEncodedResponseStatusRange(t *testing.T) {
	for _, status := range []int{199, 600} {
		if _, err := defaultEncodedResponse([]byte{1}, httpx.Response{Status: status}); err == nil || err.Error() != "init[\"status\"] must be in the range of 200 to 599, inclusive." {
			t.Fatal(status, err)
		}
	}
}
