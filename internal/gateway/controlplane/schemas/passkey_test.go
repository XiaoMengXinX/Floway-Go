package schemas

import (
	"strings"
	"testing"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func TestPasskeyBodies(t *testing.T) {
	max := strings.Repeat("😀", 64)
	challenge := strings.Repeat("😀", 128)
	for _, tc := range []struct {
		name  string
		valid bool
	}{
		{"  ", false}, {" " + max + " ", true}, {max + "a", false},
	} {
		v, err := z.Parse(t.Context(), RenamePasskeyBody, j.NewObject(j.M("name", tc.name)))
		if (err == nil) != tc.valid || err == nil && v.(*j.Object).Field("name") != max {
			t.Fatalf("rename %q: %v %v", tc.name, v, err)
		}
	}
	for _, tc := range []struct {
		field string
		value j.Value
	}{
		{"valid", " "}, {"valid", " " + max + " "}, {"challengeId", challenge + " "}, {"challengeId", ""}, {"name", nil}, {"name", max + "a"},
		{"clientExtensionResults", nil}, {"clientExtensionResults", j.NewArray()}, {"authenticatorAttachment", "usb"},
		{"transports", "internal"}, {"publicKeyAlgorithm", "-7"}, {"attestationObject", ""}, {"clientDataJSON", nil},
	} {
		inner := j.NewObject(j.M("attestationObject", "a"), j.M("clientDataJSON", "b"), j.M("unknown", true))
		response := j.NewObject(j.M("id", "x"), j.M("rawId", "x"), j.M("type", "public-key"), j.M("clientExtensionResults", j.NewObject()), j.M("response", inner))
		body := j.NewObject(j.M("challengeId", challenge), j.M("response", response))
		switch tc.field {
		case "valid":
			body.Set("name", tc.value)
			v, err := z.Parse(t.Context(), PasskeyRegistrationFinishBody, body)
			if err != nil {
				t.Fatal(err)
			}
			parsed := v.(*j.Object)
			outer, _ := parsed.Object("response")
			fields, _ := outer.Object("response")
			if parsed.Field("name") != strings.TrimSpace(tc.value.(string)) || fields.Len() != 2 {
				t.Fatalf("parsed %v", parsed)
			}
			continue
		case "challengeId", "name":
			body.Set(tc.field, tc.value)
		case "clientExtensionResults", "authenticatorAttachment":
			response.Set(tc.field, tc.value)
		default:
			inner.Set(tc.field, tc.value)
		}
		if _, err := z.Parse(t.Context(), PasskeyRegistrationFinishBody, body); err == nil {
			t.Errorf("accepted %s = %v", tc.field, tc.value)
		}
	}
}

func TestPasskeyLoginChallengeLength(t *testing.T) {
	inner := j.NewObject(j.M("clientDataJSON", "a"), j.M("authenticatorData", "b"), j.M("signature", "c"))
	response := j.NewObject(j.M("id", "x"), j.M("rawId", "x"), j.M("type", "public-key"), j.M("clientExtensionResults", j.NewObject()), j.M("response", inner))
	challenge := strings.Repeat("😀", 128)
	body := j.NewObject(j.M("challengeId", challenge), j.M("response", response))
	if _, err := z.Parse(t.Context(), PasskeyLoginFinishBody, body); err != nil {
		t.Fatal(err)
	}
	body.Set("challengeId", challenge+" ")
	result, err := PasskeyLoginFinishBody.Run(t.Context(), body)
	if err != nil || len(result.Issues) != 1 || result.Issues[0].Message != "Too big: expected string to have <=128 characters" {
		t.Fatalf("challengeId: %v, %v", result.Issues, err)
	}
}

func TestRegistrationNameBeforeResponse(t *testing.T) {
	body := j.NewObject(j.M("challengeId", "ok"), j.M("name", strings.Repeat("a", 65)))
	result, err := PasskeyRegistrationFinishBody.Run(t.Context(), body)
	if err != nil || len(result.Issues) == 0 || result.Issues[0].Message != passkeyNameLimit {
		t.Fatalf("expected name error first, got %v, %v", result.Issues, err)
	}
}
