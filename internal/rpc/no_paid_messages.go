package rpc

import (
	"context"
	"errors"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"

	"telesrv/internal/domain"
)

type noPaidMessagesTokenService interface {
	ExportNoPaidMessagesToken(ctx context.Context, ownerUserID int64, temporary, revoke bool, now int) (string, int, error)
	ImportNoPaidMessagesToken(ctx context.Context, ownerUserID, viewerUserID int64, token string, now int) error
}

func (r *Router) registerNoPaidMessagesHandlers(d *tlprofile.Dispatcher) {
	registerRPC[*tg.AccountToggleNoPaidMessagesExceptionRequest](d, tlprofile.SemanticMethodAccountToggleNoPaidMessagesException, func(ctx context.Context, req *tg.AccountToggleNoPaidMessagesExceptionRequest) (any, error) {
		return r.onAccountToggleNoPaidMessagesException(ctx, req)
	})
	registerRPC[*tg.ContactsExportNoPaidMessagesTokenRequest](d, tlprofile.SemanticMethodContactsExportNoPaidMessagesToken, func(ctx context.Context, req *tg.ContactsExportNoPaidMessagesTokenRequest) (any, error) {
		return r.onContactsExportNoPaidMessagesToken(ctx, req)
	})
	registerRPC[*tg.ContactsImportNoPaidMessagesTokenRequest](d, tlprofile.SemanticMethodContactsImportNoPaidMessagesToken, func(ctx context.Context, req *tg.ContactsImportNoPaidMessagesTokenRequest) (any, error) {
		return r.onContactsImportNoPaidMessagesToken(ctx, req)
	})
}

func noPaidMessagesErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrNoPaidMessagesTokenInvalid):
		return tgerr400("USER_TOKEN_INVALID")
	case errors.Is(err, domain.ErrNoPaidMessagesTokenUnavailable):
		return tgerr400("UNSUPPORTED")
	case errors.Is(err, domain.ErrPrivacyKeyInvalid), errors.Is(err, domain.ErrPrivacyRuleInvalid):
		return privacyErr(err)
	default:
		return internalErr()
	}
}

func (r *Router) pushNoPaidMessagesPrivacyUpdate(ctx context.Context, ownerUserID int64, saved domain.PrivacyRules) {
	r.invalidateRPCProjectionForUser(ownerUserID)
	r.pushUserUpdates(ctx, ownerUserID, &tg.Updates{
		Updates: []tg.UpdateClass{&tg.UpdatePrivacy{
			Key:   tgPrivacyKey(saved.Key),
			Rules: tgPrivacyRules(saved.Rules),
		}},
		Users: []tg.UserClass{},
		Chats: []tg.ChatClass{},
		Date:  int(r.clock.Now().Unix()),
		Seq:   0,
	})
}

// onAccountToggleNoPaidMessagesException implements the user-level exemption
// path: it adds the target user to the current account's
// PrivacyKeyNoPaidMessages allow-list. Monoforum-scoped require_payment
// transitions and linked Star refunds are not modelled by the local server, so
// those requests fail explicitly instead of pretending to succeed.
func (r *Router) onAccountToggleNoPaidMessagesException(ctx context.Context, req *tg.AccountToggleNoPaidMessagesExceptionRequest) (bool, error) {
	if req == nil {
		return false, inputRequestInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return false, internalErr()
	}
	if req.RequirePayment {
		return false, tgerr400("UNSUPPORTED")
	}
	if req.RefundCharged {
		return false, tgerr400("UNSUPPORTED")
	}
	if parent, hasParent := req.GetParentPeer(); hasParent && parent != nil {
		if _, err := r.checkedDomainPeerFromInputPeer(ctx, userID, parent); err != nil {
			return false, parentPeerInvalidErr()
		}
		return false, tgerr400("UNSUPPORTED")
	}
	target, found, err := r.userFromInput(ctx, userID, req.UserID)
	if err != nil {
		return false, internalErr()
	}
	if !found || target.ID == 0 || target.ID == userID {
		return false, userIDInvalidErr()
	}
	if r.deps.Privacy == nil {
		return false, internalErr()
	}
	var saved domain.PrivacyRules
	var changed bool
	if toggle, ok := r.deps.Privacy.(interface {
		ToggleAllowUser(context.Context, int64, domain.PrivacyKey, int64) (domain.PrivacyRules, bool, error)
	}); ok {
		saved, changed, err = toggle.ToggleAllowUser(ctx, userID, domain.PrivacyKeyNoPaidMessages, target.ID)
	} else {
		saved, changed, err = r.deps.Privacy.AddAllowUser(ctx, userID, domain.PrivacyKeyNoPaidMessages, target.ID)
	}
	if err != nil {
		return false, noPaidMessagesErr(err)
	}
	if changed {
		r.pushNoPaidMessagesPrivacyUpdate(ctx, userID, saved)
	}
	return true, nil
}

func (r *Router) onContactsExportNoPaidMessagesToken(ctx context.Context, req *tg.ContactsExportNoPaidMessagesTokenRequest) (*tg.ExportedNoPaidMessagesToken, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	service, ok := r.deps.Privacy.(noPaidMessagesTokenService)
	if !ok || service == nil {
		return nil, tgerr400("UNSUPPORTED")
	}
	token, expires, err := service.ExportNoPaidMessagesToken(ctx, userID, req.Temporary, req.Revoke, int(r.clock.Now().Unix()))
	if err != nil {
		return nil, noPaidMessagesErr(err)
	}
	out := &tg.ExportedNoPaidMessagesToken{
		Token: token,
		URL:   r.publicLink("no-paid-messages/" + token),
	}
	if expires > 0 {
		out.SetExpires(expires)
	}
	return out, nil
}

func (r *Router) onContactsImportNoPaidMessagesToken(ctx context.Context, req *tg.ContactsImportNoPaidMessagesTokenRequest) (tg.UserClass, error) {
	if req == nil {
		return nil, inputRequestInvalidErr()
	}
	viewerID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	owner, found, err := r.userFromInput(ctx, viewerID, req.UserID)
	if err != nil {
		return nil, internalErr()
	}
	if !found || owner.ID == 0 || owner.ID == viewerID {
		return nil, userIDInvalidErr()
	}
	service, ok := r.deps.Privacy.(noPaidMessagesTokenService)
	if !ok || service == nil {
		return nil, tgerr400("UNSUPPORTED")
	}
	if err := service.ImportNoPaidMessagesToken(ctx, owner.ID, viewerID, req.Token, int(r.clock.Now().Unix())); err != nil {
		return nil, noPaidMessagesErr(err)
	}
	if rules, err := r.deps.Privacy.GetRules(ctx, owner.ID, domain.PrivacyKeyNoPaidMessages); err == nil {
		r.pushNoPaidMessagesPrivacyUpdate(ctx, owner.ID, rules)
	} else {
		r.invalidateRPCProjectionForUser(owner.ID)
	}
	return r.tgUser(owner), nil
}
