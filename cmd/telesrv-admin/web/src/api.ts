import { withBase } from "./lib/base";
import type {
  AccountDetail,
  AccountListResponse,
  DonationChainsResponse,
  DonationDepositListResponse,
  DonationWalletStatus,
  AccountRatingDetail,
  AccountRatingListResponse,
  AdminConsoleUserList,
  AdminLoginResult,
  AdminSession,
  AuditLogListResponse,
  BotDetail,
  BotListResponse,
  BroadcastListResponse,
	GifCatalogListResponse,
  BotVerificationCountsResponse,
  BotVerifierListResponse,
  ChannelDetail,
  CustomVerificationListResponse,
  CustomVerificationRequestDetail,
  CustomVerificationRequestListResponse,
  VerificationIconListResponse,
  EmojiListResponse,
  EnvGroup,
  ServerIdentity,
  ServerStatus,
  ChannelListResponse,
  CollectibleUsernameDetail,
  CollectibleUsernameListResponse,
  CollectiblePhoneListResponse,
  CollectiblePhoneDetail,
  NameAuctionBidListResponse,
  NameAuctionListResponse,
  NameAuctionRow,
  CommandResult,
  DashboardResponse,
  GroupMessageDetail,
  GroupMessageListResponse,
  MessageDetail,
  MessageListResponse,
  ModerationCaseDetail,
  ModerationCaseRow,
  ModerationReport,
  NftGiftWalletPayload,
  OfficialStarGiftListResponse,
  ItemPricesResponse,
  PremiumPlansResponse,
  StarGiftAuctionListResponse,
  StarGiftCollectiblePreview,
  StarGiftListResponse,
  StickerSetListResponse,
  StorageObjectsResponse,
  StorageOrphanReport,
  StorageStatsResponse,
  StatsResponse,
  GiftAttributesResponse,
  StarsLedgerResponse,
  StarsTopListResponse,
  SharedDeviceGroupListResponse,
  UniqueStarGiftListResponse,
  VerificationApplicationDetail,
  VerificationApplicationListResponse,
  VerificationCountsResponse,
  LiveChatListResponse,
  LivePeerNames,
  PaymentIntentsResponse,
  PaymentProvidersResponse,
  PaymentReconcileResponse,
  ConfigResponse,
  ConfigExport,
  ConfigHistoryResponse,
  ConfigFeaturesResponse,
  ConfigFeatureDetail,
  ConfigSecretsResponse
} from "./types";

export class APIError extends Error {
  status: number;
  result?: unknown;

  constructor(status: number, message: string, result?: unknown) {
    super(message);
    this.status = status;
    this.result = result;
  }
}

// The backend publishes the CSRF token in a deliberately readable cookie and
// refuses every mutating request whose X-CSRF-Token header does not repeat it
// (cmd/telesrv-admin/security.go). Echoing it here — inside request<T> — is what
// keeps a new endpoint from silently shipping without the header.
const csrfCookieName = "telesrv_admin_csrf";
const csrfHeaderName = "X-CSRF-Token";

// Login answers with the token in the body as well as in Set-Cookie. Keeping the
// body value is the fallback for the window where the browser has not applied
// the cookie yet, or where the cookie is not readable back to the script.
let issuedCSRFToken = "";

export function rememberCSRFToken(token: string | undefined): void {
  issuedCSRFToken = (token ?? "").trim();
}

function readCSRFCookie(): string {
  if (typeof document === "undefined") return "";
  for (const chunk of document.cookie.split(";")) {
    const entry = chunk.trim();
    const separator = entry.indexOf("=");
    if (separator <= 0 || entry.slice(0, separator) !== csrfCookieName) continue;
    try {
      return decodeURIComponent(entry.slice(separator + 1));
    } catch {
      return entry.slice(separator + 1);
    }
  }
  return "";
}

// The cookie wins: it is the value the server compares against, and it survives
// a page reload that the in-memory copy does not.
export function csrfToken(): string {
  return readCSRFCookie() || issuedCSRFToken;
}

// Same classification the backend uses: GET/HEAD/OPTIONS are safe, everything
// else carries a token.
function mutatingMethod(method: string | undefined): boolean {
  const verb = (method ?? "GET").toUpperCase();
  return verb !== "GET" && verb !== "HEAD" && verb !== "OPTIONS";
}

function plainHeaders(source: HeadersInit | undefined): Record<string, string> {
  if (!source) return {};
  if (source instanceof Headers) {
    const out: Record<string, string> = {};
    source.forEach((value, key) => {
      out[key] = value;
    });
    return out;
  }
  if (Array.isArray(source)) {
    return Object.fromEntries(source);
  }
  return { ...source };
}

async function request<T>(url: string, init: RequestInit = {}): Promise<T> {
	const isForm = typeof FormData !== "undefined" && init.body instanceof FormData;
  // A multipart body must keep the boundary the browser generates, so its
  // Content-Type is left alone; the CSRF header is added either way.
  const headers: Record<string, string> = isForm ? {} : { "Content-Type": "application/json" };
  Object.assign(headers, plainHeaders(init.headers));
  if (mutatingMethod(init.method)) {
    const token = csrfToken();
    if (token) {
      headers[csrfHeaderName] = token;
    }
  }
  const response = await fetch(withBase(url), {
    credentials: "same-origin",
    ...init,
    headers
  });
  const text = await response.text();
  const data = text ? JSON.parse(text) : null;
  if (!response.ok) {
    const message = data?.error || data?.Error || data?.message || response.statusText;
    throw new APIError(response.status, message, data);
  }
  return data as T;
}

export function errorMessage(error: unknown): string {
  if (error instanceof Error) {
    return error.message;
  }
  return String(error);
}

export const api = {
  session: () => request<AdminSession>("/api/session"),
  login: async (username: string, secret: string) => {
    const result = await request<AdminLoginResult>("/api/login", {
      method: "POST",
      body: JSON.stringify({ username, secret })
    });
    // Stashed here rather than in the caller so no login path can forget it.
    rememberCSRFToken(result.csrf_token);
    return result;
  },
  logout: () => request<{ ok: boolean }>("/api/logout", { method: "POST", body: "{}" }),
  accounts: (params: URLSearchParams) => request<AccountListResponse>(`/api/accounts?${params.toString()}`),
  account: (id: number) => request<AccountDetail>(`/api/accounts/${id}`),
  sharedDeviceGroups: (params: URLSearchParams) => request<SharedDeviceGroupListResponse>(`/api/accounts/shared-devices?${params.toString()}`),
  channels: (params: URLSearchParams) => request<ChannelListResponse>(`/api/channels?${params.toString()}`),
  channel: (id: number) => request<ChannelDetail>(`/api/channels/${id}`),
  bots: (params: URLSearchParams) => request<BotListResponse>(`/api/bots?${params.toString()}`),
  bot: (id: number) => request<BotDetail>(`/api/bots/${id}`),
  broadcasts: (params: URLSearchParams) => request<BroadcastListResponse>(`/api/broadcasts?${params.toString()}`),
  premiumPlans: () => request<PremiumPlansResponse>("/api/premium/plans"),
  collectibleUsernames: (params: URLSearchParams) =>
    request<CollectibleUsernameListResponse>(`/api/collectible-usernames?${params.toString()}`),
  collectibleUsername: (id: string) =>
    request<CollectibleUsernameDetail>(`/api/collectible-usernames/${encodeURIComponent(id)}`),
  collectiblePhones: (params: URLSearchParams) =>
    request<CollectiblePhoneListResponse>(`/api/collectible-phones?${params.toString()}`),
  collectiblePhone: (id: string) =>
    request<CollectiblePhoneDetail>(`/api/collectible-phones/${encodeURIComponent(id)}`),
  nameAuctions: (params?: URLSearchParams) => {
    const query = params && params.toString() ? `?${params.toString()}` : "";
    return request<NameAuctionListResponse>(`/api/name-auctions${query}`);
  },
  nameAuctionBids: (id: number) =>
    request<NameAuctionBidListResponse>(`/api/name-auctions/${id}/bids`),
  openNameAuction: (payload: Record<string, unknown>) =>
    request<{ auction: NameAuctionRow }>("/api/name-auctions/open", { method: "POST", body: JSON.stringify(payload) }),
  bidNameAuction: (payload: Record<string, unknown>) =>
    request<{ auction: NameAuctionRow }>("/api/name-auctions/bid", { method: "POST", body: JSON.stringify(payload) }),
  settleNameAuction: (payload: Record<string, unknown>) =>
    request<{ auction: NameAuctionRow }>("/api/name-auctions/settle", { method: "POST", body: JSON.stringify(payload) }),
  nftGifts: (params: URLSearchParams) =>
    request<UniqueStarGiftListResponse>(`/api/nft-gifts?${params.toString()}`),
  accountRatings: (params: URLSearchParams) =>
    request<AccountRatingListResponse>(`/api/account-ratings?${params.toString()}`),
  accountRating: (userID: string) =>
    request<AccountRatingDetail>(`/api/account-ratings/${encodeURIComponent(userID)}`),
  starsTop: (params: URLSearchParams) => request<StarsTopListResponse>(`/api/stars/top?${params.toString()}`),
  // The account id is an int64 decimal string end to end, so it is never parsed
  // into a number on the way to the URL.
  starsLedger: (userID: string, params: URLSearchParams) =>
    request<StarsLedgerResponse>(`/api/stars/ledger/${encodeURIComponent(userID)}?${params.toString()}`),
  dashboard: () => request<DashboardResponse>("/api/dashboard"),
  donationWalletStatus: () => request<DonationWalletStatus>("/api/donations/wallet"),
  donationChains: () => request<DonationChainsResponse>("/api/donations/chains"),
  donationDeposits: (params: URLSearchParams) => request<DonationDepositListResponse>(`/api/donations/deposits?${params.toString()}`),
  itemPrices: () => request<ItemPricesResponse>("/api/item-prices"),
  paymentProviders: () => request<PaymentProvidersResponse>("/api/payments/providers"),
  paymentIntents: () => request<PaymentIntentsResponse>("/api/payments/intents"),
  paymentReconcile: () => request<PaymentReconcileResponse>("/api/payments/reconcile", { method: "POST", body: "{}" }),
  paymentIntentRetry: (token: string) =>
    request<{ reset: boolean }>(`/api/payments/intents/${encodeURIComponent(token)}/retry`, { method: "POST", body: "{}" }),
  storageStats: () => request<StorageStatsResponse>("/api/storage/stats"),
  storageObjects: (params: URLSearchParams) =>
    request<StorageObjectsResponse>(`/api/storage/objects?${params.toString()}`),
  storageOrphans: () => request<StorageOrphanReport>("/api/storage/orphans"),
  purgeStorageOrphans: (payload: Record<string, unknown>) =>
    request<CommandResult>("/api/actions/purge-storage-orphans", { method: "POST", body: JSON.stringify(payload) }),
  stats: (days?: number) => {
    const params = days && days > 0 ? `?days=${days}` : "";
    return request<StatsResponse>(`/api/stats${params}`);
  },
  giftAttributes: (id: string) =>
    request<GiftAttributesResponse>(`/api/gifts/${encodeURIComponent(id)}/attributes`),
  verificationApplications: (params: URLSearchParams) =>
    request<VerificationApplicationListResponse>(`/api/verification/applications?${params.toString()}`),
  // The application id is an int64 decimal string end to end, so it is never
  // parsed into a number on the way to the URL.
  verificationApplication: (id: string) =>
    request<VerificationApplicationDetail>(`/api/verification/applications/${encodeURIComponent(id)}`),
  verificationCounts: () => request<VerificationCountsResponse>("/api/verification/counts"),
  // Third-party verification lives under its own prefix: the two mechanisms share
  // no state, so they share no route either.
  botVerifiers: (params: URLSearchParams) =>
    request<BotVerifierListResponse>(`/api/botverification/verifiers?${params.toString()}`),
  verificationIcons: (params: URLSearchParams) =>
    request<VerificationIconListResponse>(`/api/botverification/icons?${params.toString()}`),
  customVerifications: (params: URLSearchParams) =>
    request<CustomVerificationListResponse>(`/api/botverification/marks?${params.toString()}`),
  customVerificationRequests: (params: URLSearchParams) =>
    request<CustomVerificationRequestListResponse>(`/api/botverification/requests?${params.toString()}`),
  // The application id is an int64 decimal string end to end, so it is never parsed
  // into a number on the way to the URL.
  customVerificationRequest: (id: string) =>
    request<CustomVerificationRequestDetail>(`/api/botverification/requests/${encodeURIComponent(id)}`),
  botVerificationCounts: () => request<BotVerificationCountsResponse>("/api/botverification/counts"),
  emoji: (params: URLSearchParams) => request<EmojiListResponse>(`/api/emoji?${params.toString()}`),
  emojiAnimation: (documentID: string) => request<Record<string, unknown>>(`/api/emoji/${encodeURIComponent(documentID)}/animation`),
  messages: (params: URLSearchParams) => request<MessageListResponse>(`/api/messages?${params.toString()}`),
  // The dialog cursor is present when before_peer_id is: a dialog without a
  // top message has top_message_date 0, so before_date may legitimately be 0.
  liveChats: (userID: number, beforeDate?: number, beforePeerID?: number) => {
    const params = new URLSearchParams({ user_id: String(userID) });
    if (beforePeerID !== undefined && beforePeerID > 0) {
      params.set("before_date", String(beforeDate ?? 0));
      params.set("before_peer_id", String(beforePeerID));
    }
    return request<LiveChatListResponse>(`/api/live/chats?${params.toString()}`);
  },
  livePeers: (users: number[], channels: number[]) => {
    const params = new URLSearchParams();
    if (users.length) params.set("users", users.join(","));
    if (channels.length) params.set("channels", channels.join(","));
    return request<LivePeerNames>(`/api/live/peers?${params.toString()}`);
  },
  mediaURL: (key: string) => withBase(`/api/live/media?key=${encodeURIComponent(key)}`),
  // Preview route scoped to storage.read, for the storage page's object list.
  storageMediaURL: (key: string) => withBase(`/api/storage/media?key=${encodeURIComponent(key)}`),
  message: (ownerUserID: number, msgID: number) => {
    const params = new URLSearchParams({ owner_user_id: String(ownerUserID), msg_id: String(msgID) });
    return request<MessageDetail>(`/api/messages/detail?${params.toString()}`);
  },
  groupMessages: (params: URLSearchParams) => request<GroupMessageListResponse>(`/api/messages/groups?${params.toString()}`),
  groupMessage: (channelID: number, msgID: number) => {
    const params = new URLSearchParams({ channel_id: String(channelID), msg_id: String(msgID) });
    return request<GroupMessageDetail>(`/api/messages/groups/detail?${params.toString()}`);
  },
  moderationCases: (params: URLSearchParams) =>
    request<{ cases: ModerationCaseRow[] }>(`/api/moderation/cases?${params.toString()}`),
  moderationCase: (id: number) =>
    request<ModerationCaseDetail>(`/api/moderation/cases/${id}`),
  moderationReport: (id: number) =>
    request<ModerationReport>(`/api/moderation/reports/${id}`),
  claimModerationCase: (id: number, expectedVersion: number) =>
    request<ModerationCaseRow>(`/api/moderation/cases/${id}/claim`, {
      method: "POST",
      body: JSON.stringify({ expected_version: expectedVersion })
    }),
  decideModerationCase: (id: number, payload: Record<string, unknown>) =>
    request<{ created: boolean; case: ModerationCaseDetail }>(`/api/moderation/cases/${id}/decide`, {
      method: "POST",
      body: JSON.stringify(payload)
    }),
  reviewModerationAppeal: (caseID: number, appealID: number, payload: Record<string, unknown>) =>
    request<{ created: boolean; case: ModerationCaseDetail }>(`/api/moderation/cases/${caseID}/appeals/${appealID}/review`, {
      method: "POST",
      body: JSON.stringify(payload)
    }),
	gifts: (includeDisabled = false) => request<StarGiftListResponse>(includeDisabled ? "/api/gifts?include_disabled=true" : "/api/gifts"),
	auctions: () => request<StarGiftAuctionListResponse>("/api/auctions"),
	officialGifts: () => request<OfficialStarGiftListResponse>("/api/official-gifts"),
	officialGiftAnimation: (id: string) => request<Record<string, unknown>>(`/api/official-gifts/${encodeURIComponent(id)}/animation`),
	giftAnimation: (id: string) => request<Record<string, unknown>>(`/api/gifts/${encodeURIComponent(id)}/animation`),
	giftCollectibles: (id: string) => request<StarGiftCollectiblePreview>(`/api/gifts/${encodeURIComponent(id)}/collectibles`),
	giftCollectibleAnimation: (giftID: string, kind: "model" | "pattern", attributeID: string) => request<Record<string, unknown>>(`/api/gifts/${encodeURIComponent(giftID)}/collectibles/${kind}/${encodeURIComponent(attributeID)}/animation`),
	importGift: (form: FormData) => request<CommandResult>("/api/actions/import-gift", { method: "POST", body: form }),
	importGiftPack: (form: FormData) => request<CommandResult>("/api/actions/import-gift-pack", { method: "POST", body: form }),
	importOfficialGift: (payload: Record<string, unknown>) => request<CommandResult>("/api/actions/import-official-gift", { method: "POST", body: JSON.stringify(payload) }),
	publishGiftCollectibles: (giftID: string, form: FormData) => request<CommandResult>(`/api/actions/publish-gift-collectibles?gift_id=${encodeURIComponent(giftID)}`, { method: "POST", body: form }),
	setNftGiftWallet: (payload: NftGiftWalletPayload) =>
		request<CommandResult>("/api/actions/set-nft-gift-wallet", { method: "POST", body: JSON.stringify(payload) }),
	gifCatalog: () => request<GifCatalogListResponse>("/api/gif-catalog"),
	stickerSets: (kind: "stickers" | "emoji") => request<StickerSetListResponse>(`/api/stickers?kind=${encodeURIComponent(kind)}`),
	stickerSetDocuments: (setID: string) => request<{ document_ids: string[] }>(`/api/stickers/${encodeURIComponent(setID)}/documents`),
	stickerDocumentAnimationURL: (documentID: string) => withBase(`/api/stickers/documents/${encodeURIComponent(documentID)}/animation`),
	gifCatalogDocumentPreviewURL: (documentID: string) => withBase(`/api/gif-catalog/documents/${encodeURIComponent(documentID)}/preview`),
	createStickerSet: (form: FormData) => request<CommandResult>("/api/actions/create-sticker-set", { method: "POST", body: form }),
	addStickerToSet: (form: FormData) => request<CommandResult>("/api/actions/add-sticker-to-set", { method: "POST", body: form }),
	createGifCatalogEntry: (form: FormData) => request<CommandResult>("/api/actions/create-gif-catalog-entry", { method: "POST", body: form }),
	setAccountAvatar: (form: FormData) => request<CommandResult>("/api/actions/set-account-avatar", { method: "POST", body: form }),
	setChannelAvatar: (form: FormData) => request<CommandResult>("/api/actions/set-channel-avatar", { method: "POST", body: form }),
  adminUsers: () => request<AdminConsoleUserList>("/api/admin-users"),
  auditLogs: (params: URLSearchParams) => request<AuditLogListResponse>(`/api/audit-logs?${params.toString()}`),
  // Server Settings -- identity and login-notification template overrides are
  // saved through the generic action() below; the read side and status probes
  // have their own GETs, and the icon upload is multipart (a base64 body would
  // inflate a file ~33% and decodeAction's 1MiB cap would reject it before the
  // handler ever saw it -- see serversettings.go).
  serverIdentity: () => request<ServerIdentity>("/api/server/identity"),
  serverEnv: () => request<EnvGroup[]>("/api/server/env"),
  serverStatus: () => request<ServerStatus>("/api/server/status"),
  // Configuration Center. Writes go through the generic action() below so they
  // use the same reason + dry_run + confirm flow as every other audited command.
  serverConfig: () => request<ConfigResponse>("/api/server/config"),
  serverConfigExport: () => request<ConfigExport>("/api/server/config/export"),
  serverConfigHistory: (params: URLSearchParams) =>
    request<ConfigHistoryResponse>(`/api/server/config/history?${params.toString()}`),
  patchServerConfig: (payload: { expected_version: number; changes: Record<string, string | null> }) =>
    request<{ dry_run: boolean; affected: unknown[]; restart_required: boolean }>("/api/server/config", {
      method: "PATCH",
      body: JSON.stringify(payload)
    }),
  serverFeatures: () => request<ConfigFeaturesResponse>("/api/server/features"),
  serverFeature: (id: string) => request<ConfigFeatureDetail>(`/api/server/features/${encodeURIComponent(id)}`),
  serverSecrets: () => request<ConfigSecretsResponse>("/api/server/secrets"),
  testFeature: (feature: string) =>
    request<{ feature: string; status: string; detail: string }>("/api/actions/test-feature", {
      method: "POST",
      body: JSON.stringify({ feature })
    }),
  serverIconURL: (bust = 0) => withBase(`/api/server/icon?_=${bust}`),
  // The login screen renders before a session exists, so it cannot read the
  // server.manage-gated icon route. This one is public and serves the same
  // bytes; the page falls back to /logo.png on a 404 (no icon configured).
  publicServerIconURL: (bust = 0) => withBase(`/api/public/icon?_=${bust}`),
  uploadServerIcon: (form: FormData) => request<CommandResult>("/api/actions/upload-server-icon", { method: "POST", body: form }),
  // action posts an audited command. A FormData body is sent as multipart -- the
// browser sets the boundary and request() leaves Content-Type alone for it --
// which is how the archive and directory uploads post a file alongside the
// reason and command id.
action: (path: string, payload: Record<string, unknown> | FormData) => request<CommandResult>(path, {
    method: "POST",
    body: payload instanceof FormData ? payload : JSON.stringify(payload)
  })
};
