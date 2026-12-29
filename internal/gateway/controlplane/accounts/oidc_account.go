package accounts

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/oidc"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
)

var invalidUsernameRun = regexp.MustCompile(`[^a-zA-Z0-9_.-]+`)

func baseUsername(preferred *string) string {
	if preferred != nil {
		name := strings.Trim(invalidUsernameRun.ReplaceAllString(*preferred, "-"), "-")
		if name != "" {
			return name[:min(len(name), 64)]
		}
	}
	return "sso-user"
}

func numberedUsername(base string, n int) string {
	if n == 1 {
		return base
	}
	suffix := "-" + strconv.Itoa(n)
	return base[:min(len(base), 64-len(suffix))] + suffix
}

func (d Deps) signInProviderAccount(ctx context.Context, a oidc.ProviderAccount, groups []int64) (*repo.User, error) {
	identities := d.Repo.ExternalIdentities
	binding, err := identities.Find(ctx, a.Issuer, a.Subject)
	if err != nil {
		return nil, err
	}
	providerName := a.Subject
	if a.PreferredUsername != nil {
		providerName = *a.PreferredUsername
	}
	created := false
	if binding == nil {
		input := repo.ExternalUserProvision{
			Issuer: a.Issuer, Subject: a.Subject, ProviderUsername: providerName,
			IDTokenClaims: a.IDTokenClaims, Email: a.Email, GroupIDs: groups,
		}
		result, err := d.provisionExternalUser(ctx, input, baseUsername(a.PreferredUsername))
		if err != nil {
			return nil, err
		}
		binding, err = identities.Find(ctx, a.Issuer, a.Subject)
		if err != nil {
			return nil, err
		}
		if binding == nil {
			return nil, fmt.Errorf("external identity is missing after provisioning reported %s", result)
		}
		created = result == "created"
	}
	user, err := d.Repo.Users.GetByID(ctx, binding.UserID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, &oidc.Failure{Code: "account_removed", Message: fmt.Sprintf("the user bound to this identity (%d) was deleted", binding.UserID)}
	}
	if !created {
		if err := identities.UpdateSnapshot(ctx, a.Issuer, a.Subject, providerName, a.IDTokenClaims); err != nil {
			return nil, err
		}
	}
	return user, nil
}

func (d Deps) provisionExternalUser(ctx context.Context, input repo.ExternalUserProvision, base string) (string, error) {
	for n := 1; n <= 100; {
		input.Username = numberedUsername(base, n)
		secret, err := d.serverSecret()
		if err != nil {
			return "", err
		}
		input.DefaultKey = repo.ExternalUserKey{ID: d.UUID(), Name: "Default", Key: d.Token(), ServerSecret: secret}
		input.CreatedAt = d.isoNow()
		result, err := d.Repo.ExternalIdentities.ProvisionUser(ctx, input)
		if err != nil {
			return "", err
		}
		switch result {
		case "group-missing":
			ids := make([]string, len(input.GroupIDs))
			for i, id := range input.GroupIDs {
				ids[i] = strconv.FormatInt(id, 10)
			}
			return "", &oidc.Failure{Code: "misconfigured", Message: "a default group (" + strings.Join(ids, ", ") + ") was deleted"}
		case "username-taken":
			n++
		case "email-taken":
			input.Email = nil
		default:
			return result, nil
		}
	}
	return "", errors.New("no free username within 100 attempts for a new external user")
}
