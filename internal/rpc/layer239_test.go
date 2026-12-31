package rpc

import (
	"context"
	"testing"
	"time"

	"github.com/iamxvbaba/td/bin"
	"github.com/iamxvbaba/td/clock"
	"github.com/iamxvbaba/td/tg"
	"github.com/iamxvbaba/td/tgerr"
	"github.com/iamxvbaba/td/tlprofile"
	"go.uber.org/zap/zaptest"

	agentapp "telesrv/internal/app/agent"
	appchannels "telesrv/internal/app/channels"
	simbindapp "telesrv/internal/app/simbind"
	usernamesapp "telesrv/internal/app/usernames"
	appusers "telesrv/internal/app/users"
	"telesrv/internal/domain"
	"telesrv/internal/store/memory"
)

// Layer 239 is the canonical profile. The server must admit it, keep it as the
// session default and never clamp it to an older profile.
func TestLayer239IsSupportedCanonicalProfile(t *testing.T) {
	profile, ok := tlprofile.ResolveProfile(239)
	if !ok || profile != tlprofile.Profile239 {
		t.Fatalf("ResolveProfile(239) = %d, %v, want Profile239", profile, ok)
	}
	if !isSupportedLayer(239) {
		t.Fatal("isSupportedLayer(239) = false, want true")
	}
	if isSupportedLayer(240) {
		t.Fatal("isSupportedLayer(240) = true, want false for an ungenerated future layer")
	}
	if int(tlprofile.ProfileCanonical) != 239 {
		t.Fatalf("canonical profile = %d, want 239", tlprofile.ProfileCanonical)
	}
	if currentClientLayer != 239 {
		t.Fatalf("currentClientLayer = %d, want 239", currentClientLayer)
	}
}

func TestLayer239MethodsRegistered(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	methods := []tlprofile.SemanticID{
		tlprofile.SemanticMethodAgentGetProviders,
		tlprofile.SemanticMethodAgentGetSettings,
		tlprofile.SemanticMethodAgentGetModels,
		tlprofile.SemanticMethodAgentConnect,
		tlprofile.SemanticMethodAgentDisconnect,
		tlprofile.SemanticMethodAgentSetActiveProvider,
		tlprofile.SemanticMethodAgentSetModel,
		tlprofile.SemanticMethodAgentSetEffort,
		tlprofile.SemanticMethodAccountRequestSimBindNative,
		tlprofile.SemanticMethodAccountConfirmSimBindNative,
		tlprofile.SemanticMethodAccountReportSimStatus,
		tlprofile.SemanticMethodFragmentAssignUsername,
		tlprofile.SemanticMethodPaymentsGetUnlistedStarGifts,
	}
	for _, method := range methods {
		if !r.dispatcher.Has(method) {
			t.Fatalf("Layer 239 method %#016x is not registered", uint64(method))
		}
	}
}

func TestLayer239AgentFailsClosedWithoutService(t *testing.T) {
	r := New(Config{}, Deps{}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 7)
	request := &tg.AgentGetSettingsRequest{}
	body := encodeExactLayerRPC(t, tlprofile.ProfileCanonical, request)
	admitted, err := r.AdmitLayer(tlprofile.ProfileCanonical, &body, tlprofile.Limits{})
	if err != nil {
		t.Fatalf("admit canonical %T: %v", request, err)
	}
	if _, _, err := r.DispatchAdmitted(ctx, [8]byte{}, 0, 0, 1, admitted); !tgerr.Is(err, "AGENT_UNAVAILABLE") {
		t.Fatalf("dispatch canonical %T err = %v, want AGENT_UNAVAILABLE", request, err)
	}
}

func TestLayer239AgentSettingsRoundTrip(t *testing.T) {
	service := agentapp.New(agentapp.Config{
		Store: memory.NewAgentSettingsStore(),
		Providers: []domain.AgentProvider{{
			ID: "provider", Title: "Provider", Vendor: "Vendor", KeyURL: "https://example.test/key",
			ModelsSearchable: true,
			Models: []domain.AgentModel{
				{ID: "model-a", Name: "Model A", Description: "first", EffortSupported: true},
				{ID: "model-b", Name: "Model B"},
			},
		}},
		Clock: clock.System.Now,
	})
	r := New(Config{}, Deps{Agent: service}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 7)

	providers, err := r.onAgentGetProviders(ctx, &tg.AgentGetProvidersRequest{})
	if err != nil {
		t.Fatalf("getProviders: %v", err)
	}
	list, ok := providers.(*tg.AgentProviders)
	if !ok || len(list.Providers) != 1 || list.Providers[0].ID != "provider" {
		t.Fatalf("providers = %#v", providers)
	}
	if cached, err := r.onAgentGetProviders(ctx, &tg.AgentGetProvidersRequest{Hash: list.Hash}); err != nil {
		t.Fatalf("getProviders cached: %v", err)
	} else if _, ok := cached.(*tg.AgentProvidersNotModified); !ok {
		t.Fatalf("cached providers = %T, want not modified", cached)
	}

	models, err := r.onAgentGetModels(ctx, &tg.AgentGetModelsRequest{Provider: "provider", Limit: 1})
	if err != nil {
		t.Fatalf("getModels: %v", err)
	}
	if next, ok := models.GetNextOffset(); len(models.Models) != 1 || !ok || next != "1" {
		t.Fatalf("getModels = %#v, %v", models, err)
	}
	settings, err := r.onAgentConnect(ctx, &tg.AgentConnectRequest{Provider: "provider", Key: "secret-key-1234"})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if active, ok := settings.GetActiveProvider(); !ok || active != "provider" || len(settings.Keys) != 1 || settings.Keys[0].KeyLast4 != "1234" {
		t.Fatalf("connect settings = %#v", settings)
	}
	if _, err := r.onAgentSetModel(ctx, &tg.AgentSetModelRequest{Model: "model-a"}); err != nil {
		t.Fatalf("setModel: %v", err)
	}
	settings, err = r.onAgentSetEffort(ctx, &tg.AgentSetEffortRequest{Effort: "high"})
	if err != nil {
		t.Fatalf("setEffort: %v", err)
	}
	if modelName, ok := settings.GetModelName(); settings.Model != "model-a" || !ok || modelName != "Model A" || settings.Effort != "high" || !settings.GetEffortSupported() {
		t.Fatalf("settings after set = %#v", settings)
	}
	if _, err := r.onAgentSetModel(ctx, &tg.AgentSetModelRequest{Model: "missing"}); !tgerr.Is(err, "AGENT_MODEL_INVALID") {
		t.Fatalf("unknown model err = %v, want AGENT_MODEL_INVALID", err)
	}
	// Switching to a model without effort support clears the selected effort,
	// and SetEffort is rejected while the active model does not support it.
	settings, err = r.onAgentSetModel(ctx, &tg.AgentSetModelRequest{Model: "model-b"})
	if err != nil {
		t.Fatalf("setModel model-b: %v", err)
	}
	if settings.Effort != "" || settings.GetEffortSupported() {
		t.Fatalf("settings on non-effort model = %#v, want cleared effort and unsupported", settings)
	}
	if _, err := r.onAgentSetEffort(ctx, &tg.AgentSetEffortRequest{Effort: "high"}); !tgerr.Is(err, "AGENT_EFFORT_INVALID") {
		t.Fatalf("setEffort on non-effort model err = %v, want AGENT_EFFORT_INVALID", err)
	}
	settings, err = r.onAgentDisconnect(ctx, &tg.AgentDisconnectRequest{Provider: "provider"})
	if err != nil || len(settings.Keys) != 0 {
		t.Fatalf("disconnect = %#v, %v", settings, err)
	}
	if active, ok := settings.GetActiveProvider(); ok || active != "" {
		t.Fatalf("disconnect active provider = %q, %v", active, ok)
	}
}

func TestLayer239NativeSimBindRoundTrip(t *testing.T) {
	service := simbindapp.New(simbindapp.Config{
		Store: memory.NewSIMBindStore(), Code: "12345", Clock: func() time.Time { return time.Unix(1_700_000_000, 0) },
	})
	r := New(Config{}, Deps{SIMBind: service}, zaptest.NewLogger(t), clock.System)
	ctx := WithAuthKeyID(WithUserID(context.Background(), 7), [8]byte{1})

	nonce, err := r.onAccountRequestSimBindNative(ctx, &tg.AccountRequestSimBindNativeRequest{})
	if err != nil || nonce.Nonce == "" {
		t.Fatalf("requestSimBindNative = %#v, %v", nonce, err)
	}
	matched := &tg.InputSimStatus{Status: &tg.SimMatchStatusMatched{}, Trigger: "login", Seq: 4, CheckDate: 100}
	updates, err := r.onAccountConfirmSimBindNative(ctx, &tg.AccountConfirmSimBindNativeRequest{Nonce: nonce.Nonce, Status: *matched})
	if err != nil {
		t.Fatalf("confirmSimBindNative: %v", err)
	}
	if !simBindUpdatesBound(updates) {
		t.Fatalf("confirmSimBindNative updates = %#v", updates)
	}
	state, err := service.GetState(ctx, 7)
	if err != nil || !state.Bound || state.LastSeq != 4 || state.NextCheck != 100 || state.Prompt != "" {
		t.Fatalf("state = %#v, %v", state, err)
	}

	warning := &tg.InputSimStatus{Status: &tg.SimMatchStatusNumberMismatch{}, Trigger: "resume", Seq: 9, CheckDate: 200}
	updates, err = r.onAccountReportSimStatus(ctx, &tg.AccountReportSimStatusRequest{Status: *warning})
	if err != nil {
		t.Fatalf("reportSimStatus: %v", err)
	}
	value := updates.(*tg.Updates).Updates[0].(*tg.UpdateSimBindState).State
	lastSeq, hasSeq := value.GetLastSeq()
	nextCheck, hasCheck := value.GetNextCheck()
	if !value.GetBound() || !hasSeq || lastSeq != 9 || !hasCheck || nextCheck != 200 {
		t.Fatalf("reported state = %#v", value)
	}
	prompt, ok := value.GetPrompt()
	if !ok {
		t.Fatalf("reported state prompt missing: %#v", value)
	}
	if _, ok := prompt.(*tg.SimBindPromptWarning); !ok {
		t.Fatalf("reported prompt = %T, want warning", prompt)
	}
}

func TestLayer239CollectibleInfoVectorsAndAssign(t *testing.T) {
	registry := newFakeUsernameRegistry()
	f := newUsernameProjectionFixture(t, registry)
	ownerPeer := domain.Peer{Type: domain.PeerTypeUser, ID: f.owner.ID}
	registry.collectibles["collect"] = domain.CollectibleUsername{
		ID: 5, Username: "collect", Status: domain.CollectibleUsernameStatusOwned, Owner: ownerPeer,
		PurchaseDate: time.Unix(1700000000, 0), Currency: domain.CollectibleCurrencyUSD, Amount: 1,
		URL: "https://fragment.example/collect",
	}
	registry.byPeer[ownerPeer] = []domain.Username{{Username: "collect", Active: true, CollectibleID: 5}}
	ctx := WithUserID(context.Background(), f.owner.ID)
	info, err := f.router.onFragmentGetCollectibleInfo(ctx, &tg.FragmentGetCollectibleInfoRequest{
		Collectible: &tg.InputCollectibleUsername{Username: "collect"},
	})
	if err != nil {
		t.Fatalf("getCollectibleInfo: %v", err)
	}
	if info.Chats == nil || info.Users == nil || len(info.Users) != 1 {
		t.Fatalf("collectible vectors = chats:%d users:%d", len(info.Chats), len(info.Users))
	}
	if assigned, ok := info.GetAssignedTo(); !ok {
		t.Fatal("collectible assigned_to missing")
	} else if peer, ok := assigned.(*tg.PeerUser); !ok || peer.UserID != f.owner.ID {
		t.Fatalf("collectible assigned_to = %#v", assigned)
	}
	result, err := f.router.onFragmentAssignUsername(ctx, &tg.FragmentAssignUsernameRequest{Username: "collect"})
	if err != nil {
		t.Fatalf("assignUsername: %v", err)
	}
	if _, ok := result.(*tg.FragmentAssignUsernameResultAssigned); !ok {
		t.Fatalf("assign result = %T", result)
	}
}

type unlistedStarGiftRPCService struct {
	GiftsService
	last domain.StarGiftResaleFilter
	page domain.StarGiftResalePage
}

func (s *unlistedStarGiftRPCService) ListResale(_ context.Context, filter domain.StarGiftResaleFilter) (domain.StarGiftResalePage, error) {
	s.last = filter
	return s.page, nil
}

func TestLayer239UnlistedStarGifts(t *testing.T) {
	fake := &unlistedStarGiftRPCService{page: domain.StarGiftResalePage{
		Count: 1, NextOffset: "7", UnlistedCount: 1,
		Gifts: []domain.UniqueStarGift{{
			ID: 7, GiftID: 3, Title: "Gift", Slug: "gift-7", Num: 7,
			Owner: domain.Peer{Type: domain.PeerTypeUser, ID: 42}, OfferMinStars: 10,
		}},
	}}
	r := New(Config{}, Deps{Gifts: fake}, zaptest.NewLogger(t), clock.System)
	ctx := WithUserID(context.Background(), 7)
	req := &tg.PaymentsGetUnlistedStarGiftsRequest{GiftIDs: []int64{3}, Limit: 10}
	req.SetOfferable(true)
	result, err := r.onPaymentsGetUnlistedStarGifts(ctx, req)
	if err != nil {
		t.Fatalf("getUnlistedStarGifts: %v", err)
	}
	if !fake.last.UnlistedOnly || !fake.last.Offerable || len(fake.last.GiftIDs) != 1 || fake.last.GiftIDs[0] != 3 {
		t.Fatalf("filter = %#v", fake.last)
	}
	if next, ok := result.GetNextOffset(); result.Count != 1 || len(result.Gifts) != 1 || !ok || next != "7" || result.Users == nil || result.Chats == nil {
		t.Fatalf("unlisted = %#v", result)
	}
}

func tgTypeID(t *testing.T, profile tlprofile.Profile, obj bin.Object) uint32 {
	t.Helper()
	var body bin.Buffer
	if err := tlprofile.EncodeObject(profile, obj, &body); err != nil {
		t.Fatalf("encode %T at profile %d: %v", obj, profile, err)
	}
	id, err := body.PeekID()
	if err != nil {
		t.Fatalf("read id %T: %v", obj, err)
	}
	return id
}

// Moving a collectible username away and back must not collide with an earlier
// deterministic idempotency key: the third assignment to the same channel has
// to move the asset again.
func TestLayer239AssignUsernameReassignsToPreviouslyUsedTarget(t *testing.T) {
	ctx := context.Background()
	userStore := memory.NewUserStore()
	channelStore := memory.NewChannelStore()
	registry := memory.NewCollectibleUsernameStore()
	owner, err := userStore.Create(ctx, domain.User{AccessHash: 11, Phone: "15550023901", FirstName: "Owner"})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	r := New(Config{}, Deps{
		Users:    appusers.NewService(userStore),
		Channels: appchannels.NewService(channelStore),
		Usernames: usernamesapp.NewService(
			usernamesapp.WithRegistryStore(registry),
			usernamesapp.WithCollectibleStore(registry),
		),
	}, zaptest.NewLogger(t), clock.System)
	ownerCtx := WithUserID(ctx, owner.ID)
	created, err := r.onChannelsCreateChannel(ownerCtx, &tg.ChannelsCreateChannelRequest{
		Broadcast: true, Title: "Assign Target", About: "about",
	})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	channel := created.(*tg.Updates).Chats[0].(*tg.Channel)
	accountPeer := domain.Peer{Type: domain.PeerTypeUser, ID: owner.ID}
	channelPeer := domain.Peer{Type: domain.PeerTypeChannel, ID: channel.ID}
	if _, created, err := registry.MintCollectibleUsername(ctx, domain.MintCollectibleUsernameRequest{
		Username: "movecycle", Owner: accountPeer, Currency: domain.CollectibleCurrencyStars,
		Amount: 1, Actor: "test", CommandKey: "mint-movecycle",
	}); err != nil || !created {
		t.Fatalf("mint collectible: created=%v err=%v", created, err)
	}
	channelInput := &tg.InputPeerChannel{ChannelID: channel.ID, AccessHash: channel.AccessHash}
	assignChannel := func() {
		t.Helper()
		req := &tg.FragmentAssignUsernameRequest{Username: "movecycle"}
		req.SetPeer(channelInput)
		if _, err := r.onFragmentAssignUsername(ownerCtx, req); err != nil {
			t.Fatalf("assign to channel: %v", err)
		}
		if asset, err := registry.CollectibleUsername(ctx, "movecycle"); err != nil || asset.Owner != channelPeer {
			t.Fatalf("asset after channel assign = %+v err %v, want owner %+v", asset, err, channelPeer)
		}
	}
	assignAccount := func() {
		t.Helper()
		if _, err := r.onFragmentAssignUsername(ownerCtx, &tg.FragmentAssignUsernameRequest{Username: "movecycle"}); err != nil {
			t.Fatalf("assign to account: %v", err)
		}
		if asset, err := registry.CollectibleUsername(ctx, "movecycle"); err != nil || asset.Owner != accountPeer {
			t.Fatalf("asset after account assign = %+v err %v, want owner %+v", asset, err, accountPeer)
		}
	}
	assignChannel()
	assignAccount()
	// Regression: this third move reuses the step-1 target but must not replay
	// the step-1 command key and silently leave the asset on the account.
	assignChannel()
}
