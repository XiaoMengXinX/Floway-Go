package vertex

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/weburl"
)

const (
	googleTokenURI        = "https://oauth2.googleapis.com/token"
	defaultUniverseDomain = "googleapis.com"
	credentialsLabel      = malformed + "credentials: "
)

var allowedGoogleTokenURIs = map[string]bool{googleTokenURI: true, "https://accounts.google.com/o/oauth2/token": true}
var pkcs8PEM = regexp.MustCompile("(?s)^-----BEGIN PRIVATE KEY-----(.+?)-----END PRIVATE KEY-----$")

func keyData(key string) string {
	parts := pkcs8PEM.FindStringSubmatch(jsonx.Trim(key))
	if parts == nil {
		return ""
	}
	return strings.Join(strings.FieldsFunc(parts[1], jsonx.IsSpace), "")
}

func requiredString(doc *jsonx.Object, field string) (string, error) {
	s, _ := doc.String(field)
	if jsonx.Trim(s) == "" {
		return "", fmt.Errorf(credentialsLabel+"%s must be a non-empty string", field)
	}
	return s, nil
}

func optionalString(doc *jsonx.Object, field string) (string, error) {
	v := doc.Field(field)
	if v == nil || v == jsonx.Undefined {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf(credentialsLabel+"%s must be a string", field)
	}
	return s, nil
}

func tokenURIField(doc *jsonx.Object) (string, error) {
	raw, err := optionalString(doc, "token_uri")
	if err != nil {
		return "", err
	}
	if raw == "" {
		return googleTokenURI, nil
	}
	u, err := weburl.Parse(raw)
	if err != nil {
		return "", jsonx.WithCause(errors.New(credentialsLabel+"token_uri must be a Google OAuth token endpoint"), err)
	}
	endpoint := u.Origin() + u.Pathname()
	if !allowedGoogleTokenURIs[endpoint] || u.Search() != "" || u.Hash() != "" {
		return "", fmt.Errorf(credentialsLabel+"token_uri %s is not an allowed Google OAuth token endpoint", raw)
	}
	return endpoint, nil
}

func ParseCredentials(raw string) (*jsonx.Object, error) {
	v, err := jsonx.Parse(raw)
	if err != nil {
		return nil, jsonx.WithCause(errors.New(credentialsLabel+"must be the JSON document of application_default_credentials.json"), err)
	}
	doc, ok := v.(*jsonx.Object)
	if !ok {
		return nil, errors.New(credentialsLabel + "must be a JSON object")
	}
	domain, err := optionalString(doc, "universe_domain")
	if err != nil {
		return nil, err
	}
	if domain != "" && domain != defaultUniverseDomain {
		return nil, fmt.Errorf(credentialsLabel+"universe_domain %s is not supported", domain)
	}
	kind := doc.Field("type")
	out := jsonx.NewObject(jsonx.M("type", kind))
	switch kind {
	case "authorized_user":
		quota, err := optionalString(doc, "quota_project_id")
		if err != nil {
			return nil, err
		}
		id, err := requiredString(doc, "client_id")
		if err != nil {
			return nil, err
		}
		secret, err := requiredString(doc, "client_secret")
		if err != nil {
			return nil, err
		}
		refresh, err := requiredString(doc, "refresh_token")
		if err != nil {
			return nil, err
		}
		out.Set("clientId", id)
		out.Set("clientSecret", secret)
		out.Set("refreshToken", refresh)
		if quota != "" {
			out.Set("quotaProjectId", quota)
		}
	case "service_account":
		key, err := requiredString(doc, "private_key")
		if err != nil {
			return nil, err
		}
		if keyData(key) == "" {
			return nil, errors.New(credentialsLabel + "private_key must be a PKCS #8 PEM key")
		}
		kid, err := optionalString(doc, "private_key_id")
		if err != nil {
			return nil, err
		}
		project, err := optionalString(doc, "project_id")
		if err != nil {
			return nil, err
		}
		email, err := requiredString(doc, "client_email")
		if err != nil {
			return nil, err
		}
		out.Set("clientEmail", email)
		out.Set("privateKey", key)
		if kid != "" {
			out.Set("privateKeyId", kid)
		}
		if project != "" {
			out.Set("projectId", project)
		}
	default:
		got := "object"
		switch t := kind.(type) {
		case string:
			got = t
		case jsonx.Number:
			got = "number"
		case bool:
			got = "boolean"
		default:
			if kind == jsonx.Undefined {
				got = "undefined"
			}
		}
		return nil, fmt.Errorf(credentialsLabel+"type must be authorized_user or service_account, got %s", got)
	}
	uri, err := tokenURIField(doc)
	if err != nil {
		return nil, err
	}
	out.Set("tokenUri", uri)
	return out, nil
}

func CredentialsProjectID(c *jsonx.Object) string {
	field := "quotaProjectId"
	if c.Field("type") == "service_account" {
		field = "projectId"
	}
	id, _ := c.String(field)
	return id
}

func CredentialsRequestHeaders(c *jsonx.Object, projectID string) pipeline.Headers {
	if c.Field("type") == "authorized_user" {
		return pipeline.Headers{pipeline.Plain("x-goog-user-project", cmp.Or(CredentialsProjectID(c), projectID))}
	}
	return pipeline.Headers{}
}
