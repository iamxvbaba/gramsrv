package rpc

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tlprofile"

	"telesrv/internal/domain"
)

// Collectible (Fragment-style) usernames on the protocol edge.
//
// This file owns three things:
//
//   - fragment.getCollectibleInfo, the purchase-record lookup a client opens from
//     the "this username was bought on Fragment" badge;
//   - the projection overlay that turns the legacy single-username vector into
//     the full username#b4073647 list (editable slot + collectibles);
//   - the shared toggle/reorder/deactivate plumbing behind
//     account.*, channels.* and bots.* username management.
//
// Every entry point degrades: with Deps.Usernames nil (or on any registry error)
// the wire shape is exactly what it was before collectibles existed.

// registerFragment registers fragment.* RPC handlers.
func (r *Router) registerFragment(d *tlprofile.Dispatcher) {
	registerRPC[*tg.FragmentGetCollectibleInfoRequest](d, tlprofile.SemanticMethodFragmentGetCollectibleInfo, func(ctx context.Context, layerRequest *tg.FragmentGetCollectibleInfoRequest) (any, error) {
		return r.onFragmentGetCollectibleInfo(ctx, layerRequest)
	})
}

// registerFragmentAssignUsername maps the Layer 239 fragment.assignUsername
// method. It is called from registerLayer239.
func (r *Router) registerFragmentAssignUsername(d *tlprofile.Dispatcher) {
	registerRPC[*tg.FragmentAssignUsernameRequest](d, tlprofile.SemanticMethodFragmentAssignUsername, func(ctx context.Context, req *tg.FragmentAssignUsernameRequest) (any, error) {
		return r.onFragmentAssignUsername(ctx, req)
	})
}

// onFragmentGetCollectibleInfo answers fragment.getCollectibleInfo.
//
// Only inputCollectibleUsername is answerable here: this server has no
// collectible-phone registry. The method exposes only assets visible to the
// caller: their own inactive collectible, a collectible attached to a channel
// they own, or anybody's active collectible.
func (r *Router) onFragmentGetCollectibleInfo(ctx context.Context, req *tg.FragmentGetCollectibleInfoRequest) (*tg.FragmentCollectibleInfo, error) {
	if req == nil {
		return nil, collectibleInvalidErr()
	}
	// An authenticated caller is required, matching every other profile lookup.
	userID, _, err := r.currentUserID(ctx)
	if err != nil {
		return nil, internalErr()
	}
	switch collectible := req.Collectible.(type) {
	case *tg.InputCollectibleUsername:
		if collectible == nil {
			return nil, collectibleInvalidErr()
		}
		return r.collectibleUsernameInfo(ctx, userID, collectible.Username)
	case *tg.InputCollectiblePhone:
		if collectible == nil || strings.TrimSpace(collectible.Phone) == "" {
			return nil, collectibleInvalidErr()
		}
		return r.collectiblePhoneInfo(ctx, userID, collectible.Phone)
	default:
		return nil, collectibleInvalidErr()
	}
}

func (r *Router) collectiblePhoneInfo(ctx context.Context, viewerUserID int64, phone string) (*tg.FragmentCollectibleInfo, error) {
	number := domain.NormalizeCollectiblePhone(phone)
	if number == "" {
		return nil, collectibleInvalidErr()
	}
	if !domain.ValidCollectiblePhone(number) {
		return nil, collectibleNotFoundErr()
	}
	if r.deps.CollectiblePhones == nil || r.deps.Users == nil {
		return nil, collectibleNotFoundErr()
	}
	asset, err := r.deps.CollectiblePhones.CollectiblePhone(ctx, number)
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrCollectiblePhoneInvalid):
			return nil, collectibleInvalidErr()
		case errors.Is(err, domain.ErrCollectiblePhoneNotFound), errors.Is(err, domain.ErrCollectiblePhoneNotOwned), errors.Is(err, domain.ErrCollectiblePhoneBurned):
			return nil, collectibleNotFoundErr()
		default:
			return nil, internalErr()
		}
	}
	if !asset.Owned() {
		return nil, collectibleNotFoundErr()
	}
	projected, found, err := r.deps.Users.ByID(ctx, viewerUserID, asset.OwnerUserID)
	if err != nil {
		return nil, internalErr()
	}
	if !found || projected.Phone != asset.Phone {
		return nil, collectibleNotFoundErr()
	}
	info := asset.Info()
	out := &tg.FragmentCollectibleInfo{
		PurchaseDate:   info.PurchaseDate,
		Currency:       info.Currency,
		Amount:         info.Amount,
		CryptoCurrency: info.CryptoCurrency,
		CryptoAmount:   info.CryptoAmount,
		URL:            info.URL,
		Chats:          []tg.ChatClass{},
		Users:          []tg.UserClass{},
	}
	r.applyCollectibleOwnerVectors(ctx, viewerUserID, domain.Peer{Type: domain.PeerTypeUser, ID: asset.OwnerUserID}, out)
	return out, nil
}

func (r *Router) collectibleUsernameInfo(ctx context.Context, userID int64, username string) (*tg.FragmentCollectibleInfo, error) {
	name := domain.NormalizeUsername(username)
	// Syntax first: a name that cannot be a collectible is COLLECTIBLE_INVALID, and
	// rejecting it here keeps malformed input off the registry.
	if !domain.ValidCollectibleUsername(name) {
		return nil, collectibleInvalidErr()
	}
	if r.deps.Usernames == nil {
		return nil, collectibleNotFoundErr()
	}
	asset, err := r.deps.Usernames.Collectible(ctx, name)
	if err != nil {
		return nil, collectibleInfoErr(err)
	}
	if !asset.Owned() {
		return nil, collectibleNotFoundErr()
	}
	visible, err := r.collectibleVisibleTo(ctx, userID, asset)
	if err != nil {
		return nil, internalErr()
	}
	if !visible {
		// Do not reveal that an inactive collectible is associated with another
		// peer. The official surface intentionally collapses that state to not found.
		return nil, collectibleNotFoundErr()
	}
	info := asset.Info()
	out := &tg.FragmentCollectibleInfo{
		PurchaseDate:   info.PurchaseDate,
		Currency:       info.Currency,
		Amount:         info.Amount,
		CryptoCurrency: info.CryptoCurrency,
		CryptoAmount:   info.CryptoAmount,
		URL:            info.URL,
		Chats:          []tg.ChatClass{},
		Users:          []tg.UserClass{},
	}
	r.applyCollectibleOwnerVectors(ctx, userID, asset.Owner, out)
	return out, nil
}

// applyCollectibleOwnerVectors populates the Layer 239 assigned_to peer and
// mandatory chats/users vectors of fragment.collectibleInfo for any owned asset
// (username or phone).
func (r *Router) applyCollectibleOwnerVectors(ctx context.Context, viewerUserID int64, owner domain.Peer, out *tg.FragmentCollectibleInfo) {
	if out == nil || owner.ID == 0 {
		return
	}
	if assigned := tgPeer(owner); assigned != nil {
		out.SetAssignedTo(assigned)
	}
	switch owner.Type {
	case domain.PeerTypeUser:
		if r.deps.Users == nil {
			return
		}
		if u, found, err := r.deps.Users.ByID(ctx, viewerUserID, owner.ID); err == nil && found {
			out.Users = r.tgUsersForViewer(viewerUserID, []domain.User{u})
		}
	case domain.PeerTypeChannel:
		out.Chats = r.tgChatsForChannelIDs(ctx, viewerUserID, []int64{owner.ID})
	}
}

// onFragmentAssignUsername assigns a collectible username already owned by the
// caller (or by a channel the caller owns) to the caller's account or owned
// channel. This deployment has no Fragment TON wallet flow, so the assignment is
// applied against the local registry and answers assignUsernameResultAssigned.
func (r *Router) onFragmentAssignUsername(ctx context.Context, req *tg.FragmentAssignUsernameRequest) (tg.FragmentAssignUsernameResultClass, error) {
	if req == nil {
		return nil, collectibleInvalidErr()
	}
	userID, _, err := r.currentUserID(ctx)
	if err != nil || userID <= 0 {
		return nil, internalErr()
	}
	name := domain.NormalizeUsername(req.Username)
	if !domain.ValidCollectibleUsername(name) {
		return nil, collectibleInvalidErr()
	}
	target := domain.Peer{Type: domain.PeerTypeUser, ID: userID}
	if input, ok := req.GetPeer(); ok {
		peer, valid := r.domainPeerFromInputPeer(userID, input)
		if !valid || peer.ID == 0 {
			return nil, peerIDInvalidErr()
		}
		target = peer
	}
	switch target.Type {
	case domain.PeerTypeUser:
		if target.ID != userID {
			return nil, peerIDInvalidErr()
		}
	case domain.PeerTypeChannel:
		if !r.userOwnsChannelForUsername(ctx, userID, target.ID) {
			return nil, tgerr400("CHANNEL_PRIVATE")
		}
	default:
		return nil, peerIDInvalidErr()
	}
	if r.deps.Usernames == nil {
		return nil, collectibleNotFoundErr()
	}
	asset, err := r.deps.Usernames.Collectible(ctx, name)
	if err != nil {
		return nil, collectibleInfoErr(err)
	}
	if !asset.Owned() {
		return nil, collectibleNotFoundErr()
	}
	if !r.userMayMoveCollectible(ctx, userID, asset.Owner) {
		return nil, collectibleNotFoundErr()
	}
	if asset.Owner == target {
		return &tg.FragmentAssignUsernameResultAssigned{}, nil
	}
	if _, _, err := r.deps.Usernames.Transfer(ctx, domain.TransferCollectibleUsernameRequest{
		Username: name,
		To:       target,
		Actor:    fmt.Sprintf("user:%d", userID),
		Reason:   "fragment.assignUsername",
		// Include the asset version so moving a username away and back does not
		// collide with an earlier replay key; the owner == target check above
		// already handles a true no-op reassignment.
		CommandKey: fmt.Sprintf("fragment-assign:%d:%s:%d:%s:%d", userID, name, asset.Version, target.Type, target.ID),
	}); err != nil {
		return nil, collectibleUsernameErr(err)
	}
	r.invalidateRegistryProjection(asset.Owner)
	r.invalidateRegistryProjection(target)
	return &tg.FragmentAssignUsernameResultAssigned{}, nil
}

func (r *Router) userOwnsChannelForUsername(ctx context.Context, userID, channelID int64) bool {
	if r.deps.Channels == nil || userID <= 0 || channelID <= 0 {
		return false
	}
	view, err := r.deps.Channels.ResolveChannel(ctx, userID, channelID)
	if err != nil {
		return false
	}
	return view.Self.Role == domain.ChannelRoleCreator
}

func (r *Router) userMayMoveCollectible(ctx context.Context, userID int64, owner domain.Peer) bool {
	switch owner.Type {
	case domain.PeerTypeUser:
		return owner.ID == userID
	case domain.PeerTypeChannel:
		return r.userOwnsChannelForUsername(ctx, userID, owner.ID)
	default:
		return false
	}
}

func (r *Router) collectibleVisibleTo(ctx context.Context, userID int64, asset domain.CollectibleUsername) (bool, error) {
	if asset.Owner.Type == domain.PeerTypeUser && asset.Owner.ID == userID {
		return true, nil
	}
	list, err := r.deps.Usernames.PeerUsernames(ctx, asset.Owner)
	if err != nil {
		return false, err
	}
	for _, item := range list {
		if item.CollectibleID == asset.ID && item.Active {
			return true, nil
		}
	}
	if asset.Owner.Type != domain.PeerTypeChannel || r.deps.Channels == nil {
		return false, nil
	}
	view, err := r.deps.Channels.ResolveChannel(ctx, userID, asset.Owner.ID)
	if err != nil {
		// Inaccessible channels are indistinguishable from an inactive asset owned
		// by somebody else.
		return false, nil
	}
	return view.Self.Role == domain.ChannelRoleCreator, nil
}

func collectibleInvalidErr() error  { return tgerr400("COLLECTIBLE_INVALID") }
func collectibleNotFoundErr() error { return tgerr400("COLLECTIBLE_NOT_FOUND") }

// collectibleInfoErr maps registry lookup failures onto TL.
func collectibleInfoErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrCollectibleUsernameNotFound),
		errors.Is(err, domain.ErrUsernameNotOccupied),
		errors.Is(err, domain.ErrCollectibleUsernameBurned),
		errors.Is(err, domain.ErrCollectibleUsernameNotOwned):
		return collectibleNotFoundErr()
	case errors.Is(err, domain.ErrUsernameNotCollectible),
		errors.Is(err, domain.ErrUsernameInvalid):
		return collectibleInvalidErr()
	default:
		return internalErr()
	}
}

// collectibleUsernameErr maps registry mutation failures onto TL.
//
// domain.ErrUsernameNotCollectible and domain.ErrUsernameOrderInvalid both mean
// "the client asked for something the collectible slots cannot express" -- moving
// or deactivating the editable slot, or an order that is not a permutation of the
// peer's collectibles -- so both are USERNAME_INVALID.
func collectibleUsernameErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrUsernameNotCollectible),
		errors.Is(err, domain.ErrUsernameOrderInvalid),
		errors.Is(err, domain.ErrUsernameNotEditable),
		errors.Is(err, domain.ErrUsernameInvalid):
		return usernameInvalidErr()
	case errors.Is(err, domain.ErrUsernameNotOccupied),
		errors.Is(err, domain.ErrCollectibleUsernameNotFound),
		errors.Is(err, domain.ErrCollectibleUsernameNotOwned),
		errors.Is(err, domain.ErrCollectibleUsernameBurned):
		return usernameNotOccupiedErr()
	case errors.Is(err, domain.ErrCollectibleUsernameLimit):
		return limitInvalidErr()
	default:
		return internalErr()
	}
}

// toggleRegistryUsername is the shared body of account/channels/bots
// .toggleUsername. Callers do the permission check first.
func (r *Router) toggleRegistryUsername(ctx context.Context, peer domain.Peer, username string, active bool) error {
	name := domain.NormalizeUsername(username)
	if !domain.ValidCollectibleUsername(name) {
		return usernameInvalidErr()
	}
	changed, err := r.deps.Usernames.ToggleUsername(ctx, peer, name, active)
	if err != nil {
		return collectibleUsernameErr(err)
	}
	if !changed {
		return usernameNotModifiedErr()
	}
	r.invalidateRegistryProjection(peer)
	return nil
}

// reorderRegistryUsernames is the shared body of account/channels/bots
// .reorderUsernames.
func (r *Router) reorderRegistryUsernames(ctx context.Context, peer domain.Peer, order []string) error {
	normalized := make([]string, 0, len(order))
	for _, name := range order {
		normalized = append(normalized, domain.NormalizeUsername(name))
	}
	changed, err := r.deps.Usernames.ReorderUsernames(ctx, peer, normalized)
	if err != nil {
		if errors.Is(err, domain.ErrUsernameOrderInvalid) {
			return tgerr400("ORDER_INVALID")
		}
		return collectibleUsernameErr(err)
	}
	if !changed {
		return usernameNotModifiedErr()
	}
	r.invalidateRegistryProjection(peer)
	return nil
}

// deactivateAllRegistryUsernames is the shared body of
// channels.deactivateAllUsernames: it hides every collectible username of a peer.
//
// Deactivating an empty set is success, not USERNAME_NOT_MODIFIED: Telegram
// Desktop calls channels.deactivateAllUsernames as a step of its "set the
// username" flow, so a peer that has no collectible usernames yet -- the common
// case for a freshly created channel -- would abort that flow on a 400. The
// no-op stub this replaced also answered true, and clients depend on it.
func (r *Router) deactivateAllRegistryUsernames(ctx context.Context, peer domain.Peer) error {
	changed, err := r.deps.Usernames.DeactivateAllUsernames(ctx, peer)
	if err != nil {
		return collectibleUsernameErr(err)
	}
	if !changed {
		return nil
	}
	r.invalidateRegistryProjection(peer)
	return nil
}

// invalidateRegistryProjection drops the cached user/channel projections that
// embed the username vector, so the next getFullUser / getFullChannel rebuilds it.
func (r *Router) invalidateRegistryProjection(peer domain.Peer) {
	r.InvalidatePeerIdentityReadModel(peer)
	switch peer.Type {
	case domain.PeerTypeUser:
		r.invalidateRPCProjectionForUser(peer.ID)
	case domain.PeerTypeChannel:
		r.invalidateRPCProjectionForChannel(peer.ID)
	}
}

// applyUsernamesToPeerObjects overlays the registry onto already-projected user
// and channel objects. Per the Fragment contract, the scalar username is cleared
// and the vector is set only when a collectible is associated with the peer.
//
// It mirrors applyStoryMaxIDsToPeerObjects: one batched read-model call per
// response instead of a per-peer query, and a silent no-op whenever the read
// model is unavailable. Overlaying after projection is what keeps the ~90
// pure tgUser/tgChannel call sites untouched -- they keep emitting the legacy
// scalar, and this pass upgrades it wherever a Router-level entry point runs.
func (r *Router) applyUsernamesToPeerObjects(ctx context.Context, users []tg.UserClass, chats []tg.ChatClass) {
	if r.deps.Usernames == nil || len(users)+len(chats) == 0 {
		return
	}
	peers := make([]domain.Peer, 0, len(users)+len(chats))
	seen := make(map[domain.Peer]struct{}, len(users)+len(chats))
	peers = appendUsernameProjectionPeers(peers, seen, users, chats)
	if len(peers) == 0 {
		return
	}
	byPeer := r.usernameRegistryMap(ctx, peers)
	if len(byPeer) == 0 {
		return
	}
	applyUsernamesFromRegistry(users, chats, byPeer)
}

// applyUsernamesToUpdatesBatch projects one username-registry snapshot over a
// whole outbox claim. A claim may contain repeated peer objects for several
// events and viewers; collecting the peer union first keeps the hot path at one
// registry round trip rather than one read per event or online session.
func (r *Router) applyUsernamesToUpdatesBatch(ctx context.Context, updates []*tg.Updates) {
	if r.deps.Usernames == nil || len(updates) == 0 {
		return
	}
	peerCapacity := 0
	for _, update := range updates {
		if update != nil {
			peerCapacity += len(update.Users) + len(update.Chats)
		}
	}
	if peerCapacity == 0 {
		return
	}
	peers := make([]domain.Peer, 0, peerCapacity)
	seen := make(map[domain.Peer]struct{}, peerCapacity)
	for _, update := range updates {
		if update == nil {
			continue
		}
		peers = appendUsernameProjectionPeers(peers, seen, update.Users, update.Chats)
	}
	if len(peers) == 0 {
		return
	}
	byPeer := r.usernameRegistryMap(ctx, peers)
	if len(byPeer) == 0 {
		return
	}
	for _, update := range updates {
		if update != nil {
			applyUsernamesFromRegistry(update.Users, update.Chats, byPeer)
		}
	}
}

func appendUsernameProjectionPeers(peers []domain.Peer, seen map[domain.Peer]struct{}, users []tg.UserClass, chats []tg.ChatClass) []domain.Peer {
	addPeer := func(peer domain.Peer) {
		if peer.ID == 0 {
			return
		}
		if _, ok := seen[peer]; ok {
			return
		}
		seen[peer] = struct{}{}
		peers = append(peers, peer)
	}
	for _, item := range users {
		if u, ok := item.(*tg.User); ok && u != nil && !u.Deleted {
			addPeer(domain.Peer{Type: domain.PeerTypeUser, ID: u.ID})
		}
	}
	for _, item := range chats {
		if ch, ok := item.(*tg.Channel); ok && ch != nil {
			addPeer(domain.Peer{Type: domain.PeerTypeChannel, ID: ch.ID})
		}
	}
	return peers
}

// applyUsernamesFromRegistry applies a previously loaded registry snapshot.
// Notification fan-out uses this form so one peer-wide read does not become one
// database query per online viewer.
func applyUsernamesFromRegistry(users []tg.UserClass, chats []tg.ChatClass, byPeer map[domain.Peer][]domain.Username) {
	if len(byPeer) == 0 {
		return
	}
	for _, item := range users {
		u, ok := item.(*tg.User)
		if !ok || u == nil || u.Deleted {
			continue
		}
		list, ok := byPeer[domain.Peer{Type: domain.PeerTypeUser, ID: u.ID}]
		if !ok || !hasCollectibleUsername(list) {
			continue
		}
		if vector := tgUsernamesFromRegistry(list, u.Username); len(vector) > 0 {
			// Official clients treat the legacy scalar and the complete vector as
			// alternative representations. TDLib rejects a User carrying both and
			// discards the complete username set, while TDesktop and DrKLO derive
			// the primary username from the first active vector entry.
			u.Flags.Unset(3)
			u.Username = ""
			u.SetUsernames(vector)
		}
	}
	for _, item := range chats {
		ch, ok := item.(*tg.Channel)
		if !ok || ch == nil {
			continue
		}
		list, ok := byPeer[domain.Peer{Type: domain.PeerTypeChannel, ID: ch.ID}]
		if !ok || !hasCollectibleUsername(list) {
			continue
		}
		// ch.Username is the flagged scalar; GetUsername reports the empty string
		// when unset, which is exactly the fallback tgUsernamesFromRegistry wants.
		scalar, _ := ch.GetUsername()
		if vector := tgUsernamesFromRegistry(list, scalar); len(vector) > 0 {
			ch.Flags.Unset(6)
			ch.Username = ""
			ch.SetUsernames(vector)
		}
	}
}

// usernameRegistryMap loads the registry for the given peers. A single peer goes
// through PeerUsernames so a one-object projection does not pay for a batch
// round trip; anything larger goes through UsernamesBatch (no N+1). Any error
// yields an empty map, which the caller treats as "keep the legacy scalar".
func (r *Router) usernameRegistryMap(ctx context.Context, peers []domain.Peer) map[domain.Peer][]domain.Username {
	if r.deps.Usernames == nil || len(peers) == 0 {
		return nil
	}
	usernames, _ := r.peerIdentityMaps(ctx, peers, true, false)
	return usernames
}

func (r *Router) loadUsernameRegistryMap(ctx context.Context, peers []domain.Peer) (map[domain.Peer][]domain.Username, error) {
	if len(peers) == 1 {
		list, err := r.deps.Usernames.PeerUsernames(ctx, peers[0])
		if err != nil {
			return nil, err
		}
		if len(list) == 0 {
			return map[domain.Peer][]domain.Username{}, nil
		}
		return map[domain.Peer][]domain.Username{peers[0]: list}, nil
	}
	byPeer, err := r.deps.Usernames.UsernamesBatch(ctx, peers)
	if err != nil {
		return nil, err
	}
	return byPeer, nil
}
