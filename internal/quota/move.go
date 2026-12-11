package quota

import (
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// Why a conversation cannot be moved off the account it is on.
const (
	// FixedOnlyAccount: no other account can serve its model.
	FixedOnlyAccount = "only_account"
	// FixedNoRoom: other accounts can serve its model, and none has quota
	// left for it.
	FixedNoRoom = "no_room"
)

// MoveTarget says where a conversation would go if its owner moved it off
// the account it is on: the first account in routing order, other than that
// one, that serves the model and has something left for it. An account
// inside its ordinary reserve still counts; one that is used up, or keeps
// what it has left for work only it can serve, does not.
//
// When there is no such account, to is empty and fixed says why. Both are
// empty when the tracker cannot tell, and then the move is not refused.
//
// It reads what is already known and asks no provider.
func (t *Tracker) MoveTarget(provider, model, fromAuthIndex string, now time.Time) (to, fixed string) {
	if t == nil {
		return "", ""
	}
	t.mu.RLock()
	creds, serves := t.creds, t.serves
	t.mu.RUnlock()
	if creds == nil {
		return "", ""
	}
	model = baseModel(model)
	var pool []*coreauth.Auth
	for _, auth := range creds.List() {
		if auth == nil || auth.Disabled || auth.Status == coreauth.StatusDisabled || providerKey(auth) != provider {
			continue
		}
		pool = append(pool, auth)
	}
	// A model the registry does not list is routed by provider only, so
	// every account of the provider is taken to serve it.
	if serves != nil && model != "" {
		var listed []*coreauth.Auth
		for _, auth := range pool {
			if serves(auth.ID, model) {
				listed = append(listed, auth)
			}
		}
		if len(listed) > 0 {
			pool = listed
		}
	}
	var others []Snapshot
	for _, auth := range pool {
		if auth.EnsureIndex() == fromAuthIndex {
			continue
		}
		snapshot, ok := t.view(auth, auth.ID, now)
		if !ok {
			// Never read: nothing is known against it.
			snapshot = Snapshot{AuthID: auth.ID, Provider: provider, Label: accountLabel(auth)}
		}
		snapshot.AuthIndex = auth.EnsureIndex()
		others = append(others, snapshot)
	}
	if len(others) == 0 {
		return "", FixedOnlyAccount
	}
	elsewhere := func(s Snapshot, name string) bool { return t.servedElsewhere(s.AuthID, name) }
	for _, account := range rank(others, model, elsewhere, now) {
		if account.Blocked && (account.Basis == coreauth.ResetBasisExhausted || account.Basis == coreauth.ResetBasisHeld) {
			continue
		}
		return account.AuthIndex, ""
	}
	return "", FixedNoRoom
}
