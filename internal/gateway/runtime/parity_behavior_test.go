package gwruntime

import (
	"fmt"
	"testing"
)

func TestJSONBodyForbidden(t *testing.T) {
	for _, status := range []int{204, 205, 304} {
		_, err := EncodedJSONResponse(nil, nil, ResponseInit{Status: status})
		if err == nil || err.Error() != fmt.Sprintf("Response constructor: Invalid response status code %d", status) {
			t.Fatal(status, err)
		}
	}
}

func TestJSONResponseInit(t *testing.T) {
	for _, status := range []int{199, 600} {
		_, err := EncodedJSONResponse(nil, nil, ResponseInit{Status: status})
		if err == nil || err.Error() != "init[\"status\"] must be in the range of 200 to 599, inclusive." {
			t.Fatal(status, err)
		}
	}
	_, err := EncodedJSONResponse(nil, nil, ResponseInit{Status: 200, StatusText: "a\nb"})
	if err == nil || err.Error() != "Invalid statusText" {
		t.Fatal(err)
	}
}

func TestExplicitResponseStatus(t *testing.T) {
	if _, err := EncodedJSONResponse(nil, nil, ResponseInit{StatusSet: true}); err == nil {
		t.Fatal("accepted explicit status zero")
	}
	r, err := EncodedJSONResponse(nil, nil, ResponseInit{Status: 65736})
	if err != nil || r.Status != 200 {
		t.Fatal(r, err)
	}
}
