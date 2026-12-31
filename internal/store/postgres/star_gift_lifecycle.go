package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"telesrv/internal/domain"
	"telesrv/internal/startinggrant"
	"telesrv/internal/store"
	"telesrv/internal/store/postgres/sqlcgen"
	"telesrv/internal/ton"
)

type StarGiftLifecycleStore struct {
	db                sqlcgen.DBTX
	messages          *MessageStore
	tonStartingGrant  int64
	startingGrantLock *startinggrant.Lock
	market            domain.StarGiftMarketPolicy
	craftDraw         func(int) (int, error)
	crossCraft        StarGiftCrossCraftGenerator
	crossCraftUsers   map[int64]bool
	crossCraftChance  int
	crossCraftBlobs   StarGiftCrossCraftBlobReader
}

type StarGiftLifecycleOption func(*StarGiftLifecycleStore)

type StarGiftCrossCraftGenerator interface {
	GenerateCrossCraft(context.Context, []domain.StarGiftCraftSource) (domain.StarGiftCollectibleAttribute, error)
}

type StarGiftCrossCraftBlobReader interface {
	Name() string
	Get(context.Context, string) ([]byte, error)
}

func WithStarGiftCrossCraftBlobReader(reader StarGiftCrossCraftBlobReader) StarGiftLifecycleOption {
	return func(s *StarGiftLifecycleStore) { s.crossCraftBlobs = reader }
}

func WithStarGiftCrossCraftGenerator(generator StarGiftCrossCraftGenerator) StarGiftLifecycleOption {
	return func(s *StarGiftLifecycleStore) { s.crossCraft = generator }
}

func WithStarGiftCrossCraftChance(chance int) StarGiftLifecycleOption {
	return func(s *StarGiftLifecycleStore) {
		if chance > 0 && chance <= 1000 {
			s.crossCraftChance = chance
		}
	}
}

func WithStarGiftMarketPolicy(policy domain.StarGiftMarketPolicy) StarGiftLifecycleOption {
	return func(s *StarGiftLifecycleStore) {
		if policy.Valid() {
			s.market = policy
		}
	}
}

// WithStarGiftCraftDraw replaces the cryptographically random craft draw.
// It exists so integration tests can cover both terminal outcomes without
// probabilistic retries; production constructors use defaultStarGiftCraftDraw.
func WithStarGiftCraftDraw(draw func(int) (int, error)) StarGiftLifecycleOption {
	return func(s *StarGiftLifecycleStore) {
		if draw != nil {
			s.craftDraw = draw
		}
	}
}

// WithStarGiftStartingGrantLock supplies the per-address lock (pepper + rolling
// budget) for the internal-TON one-time starting grant. A nil or disabled lock
// imposes no restriction (used by narrow tests).
func WithStarGiftStartingGrantLock(lock *startinggrant.Lock) StarGiftLifecycleOption {
	return func(s *StarGiftLifecycleStore) { s.startingGrantLock = lock }
}

func NewStarGiftLifecycleStore(db sqlcgen.DBTX, messages *MessageStore, tonStartingGrant int64, opts ...StarGiftLifecycleOption) *StarGiftLifecycleStore {
	if tonStartingGrant < 0 {
		tonStartingGrant = 0
	}
	s := &StarGiftLifecycleStore{db: db, messages: messages, tonStartingGrant: tonStartingGrant,
		market:    domain.StarGiftMarketPolicy{StarsProceedsPermille: 1000, TONProceedsPermille: 1000},
		craftDraw: defaultStarGiftCraftDraw}
	s.crossCraftChance = 250
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// ConvertStarGift owns the complete conversion aggregate: saved-gift terminal
// state, collection membership, owner-scoped Stars balance and transaction log.
// A channel conversion credits the channel ledger, never ActorUserID's personal
// balance. No external payment or blockchain system participates.
func (s *StarGiftLifecycleStore) ConvertStarGift(ctx context.Context, req domain.StarGiftConvertRequest) (domain.StarGiftConvertResult, error) {
	if s == nil || s.db == nil || req.ActorUserID <= 0 || !req.Ref.Valid() || req.Date <= 0 {
		return domain.StarGiftConvertResult{}, domain.ErrStarGiftNotFound
	}
	if req.Ref.Owner.Type == domain.PeerTypeUser && req.Ref.Owner.ID != req.ActorUserID {
		return domain.StarGiftConvertResult{}, domain.ErrStarGiftOwnerInvalid
	}
	if !validLifecyclePeer(req.Ref.Owner) {
		return domain.StarGiftConvertResult{}, domain.ErrStarGiftOwnerInvalid
	}

	var result domain.StarGiftConvertResult
	err := withTx(ctx, s.db, "convert star gift aggregate", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, starGiftCollectionLockKey(req.Ref.Owner)); err != nil {
			return fmt.Errorf("lock star gift owner collections: %w", err)
		}
		saved, err := lockSavedStarGiftForUpgrade(ctx, tx, req.Ref)
		if err != nil {
			return err
		}
		if saved.Converted || saved.LifecycleStatus == domain.StarGiftLifecycleConverted {
			return domain.ErrStarGiftAlreadyConverted
		}
		if !saved.LifecycleStatus.Live() || saved.UniqueGiftID != 0 {
			return domain.ErrStarGiftAlreadyUpgraded
		}
		// convert_stars is the single source of truth for conversion eligibility: gifts sent by a bot
		// are zeroed in the purchase transaction, legacy gifts are uniformly zeroed by migration 0217,
		// and gifts that never had a conversion price in the catalog are 0 too. Zero means
		// non-convertible -- reject rather than silently archive, so an old client that still shows
		// the button gets a clear error instead of quietly erasing the gift.
		if err := ensureStarGiftConvertible(ctx, tx, saved); err != nil {
			return err
		}

		from := domain.Peer{Type: domain.PeerTypeUser, ID: saved.FromUserID}
		amount := saved.ConvertStars
		var balanceAfter int64
		switch saved.Owner.Type {
		case domain.PeerTypeUser:
			if amount > 0 {
				if err := s.creditLifecycleAmount(ctx, tx, saved.Owner.ID,
					domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: amount},
					domain.StarsReasonGift, from, req.Date, "Star gift conversion"); err != nil {
					return err
				}
			}
			if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance FROM stars_balances WHERE user_id=$1),0)`, saved.Owner.ID).Scan(&balanceAfter); err != nil {
				return err
			}
		case domain.PeerTypeChannel:
			if amount > 0 {
				if err := tx.QueryRow(ctx, `INSERT INTO channel_stars_balances(channel_id,balance) VALUES($1,$2)
					ON CONFLICT(channel_id) DO UPDATE SET balance=channel_stars_balances.balance+EXCLUDED.balance,updated_at=now()
					RETURNING balance`, saved.Owner.ID, amount).Scan(&balanceAfter); err != nil {
					return fmt.Errorf("credit channel star gift conversion: %w", err)
				}
				if _, err := tx.Exec(ctx, `INSERT INTO channel_stars_transactions
					(channel_id,actor_user_id,amount,reason,peer_type,peer_id,gift_id,date)
					VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, saved.Owner.ID, req.ActorUserID, amount,
					string(domain.StarsReasonGift), string(from.Type), from.ID, saved.GiftID, req.Date); err != nil {
					return fmt.Errorf("record channel star gift conversion: %w", err)
				}
			} else if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance FROM channel_stars_balances WHERE channel_id=$1),0)`, saved.Owner.ID).Scan(&balanceAfter); err != nil {
				return err
			}
		}

		if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts
			SET converted=true,lifecycle_status='converted',unsaved=true,pinned_order=0
			WHERE id=$1`, saved.ID); err != nil {
			return fmt.Errorf("mark star gift converted: %w", err)
		}
		if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO star_gift_conversions
			(saved_gift_id,actor_user_id,owner_peer_type,owner_peer_id,amount,balance_after,converted_at)
			VALUES($1,$2,$3,$4,$5,$6,$7)`, saved.ID, req.ActorUserID, string(saved.Owner.Type),
			saved.Owner.ID, amount, balanceAfter, req.Date); err != nil {
			return fmt.Errorf("record star gift conversion command: %w", err)
		}
		saved.Converted = true
		saved.LifecycleStatus = domain.StarGiftLifecycleConverted
		saved.Unsaved = true
		saved.PinnedOrder = 0
		saved.CollectionIDs = nil
		result = domain.StarGiftConvertResult{Saved: saved, OwnerBalance: balanceAfter}
		return nil
	})
	if err != nil {
		return domain.StarGiftConvertResult{}, err
	}
	return result, nil
}

func (s *StarGiftLifecycleStore) ListResaleStarGifts(ctx context.Context, filter domain.StarGiftResaleFilter) (domain.StarGiftResalePage, error) {
	if s == nil || s.db == nil || filter.Limit <= 0 || filter.Limit > domain.MaxSavedStarGiftsLimit ||
		filter.SortByPrice && filter.SortByNum || len(filter.Offset) > domain.MaxStarGiftsOffsetBytes {
		return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
	}
	// The merged method (payments.getResaleStarGiftsMerged) lists across every gift
	// when gift_ids is empty; the legacy method always passes exactly one GiftID.
	// A non-empty GiftIDs takes precedence.
	giftIDs := filter.GiftIDs
	if len(giftIDs) == 0 && filter.GiftID > 0 {
		giftIDs = []int64{filter.GiftID}
	}
	if len(giftIDs) > domain.MaxStarGiftResaleGiftIDs {
		return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
	}
	if filter.UnlistedOnly {
		return s.listUnlistedStarGifts(ctx, filter, giftIDs)
	}
	args := []any{}
	nextArg := func(value any) string {
		args = append(args, value)
		return "$" + strconv.Itoa(len(args))
	}
	conditions := []string{"NOT u.burned", "u.owner_address=''", "NOT l.suspended"}
	if len(giftIDs) > 0 {
		conditions = append(conditions, "u.gift_id=ANY("+nextArg(giftIDs)+"::bigint[])")
	}
	// Query is a case-insensitive substring match on the collectible's title or
	// its slug. Wildcards are escaped so a '%' in the query stays literal.
	if query := strings.TrimSpace(filter.Query); query != "" {
		pattern := "%" + escapeLike(query) + "%"
		conditions = append(conditions,
			"(u.title ILIKE "+nextArg(pattern)+` ESCAPE '\' OR u.slug ILIKE `+nextArg(pattern)+` ESCAPE '\')`)
	}
	if filter.StarsOnly {
		conditions = append(conditions, "l.currency='XTR'")
	}
	if filter.ForCraft {
		conditions = append(conditions, `u.craft_chance_permille>0 AND EXISTS (
SELECT 1 FROM star_gift_collectible_models model
WHERE model.collectible_revision_id=u.collectible_revision_id AND model.crafted)`)
	}
	if len(filter.ModelIDs) > 0 {
		conditions = append(conditions, "u.model_attribute_id IN (SELECT id FROM star_gift_collectible_models WHERE document_id=ANY("+nextArg(filter.ModelIDs)+"::bigint[]))")
	}
	if len(filter.PatternIDs) > 0 {
		conditions = append(conditions, "u.pattern_attribute_id IN (SELECT id FROM star_gift_collectible_patterns WHERE document_id=ANY("+nextArg(filter.PatternIDs)+"::bigint[]))")
	}
	if len(filter.BackdropIDs) > 0 {
		conditions = append(conditions, "u.backdrop_attribute_id IN (SELECT id FROM star_gift_collectible_backdrops WHERE backdrop_id::bigint=ANY("+nextArg(filter.BackdropIDs)+"::bigint[]))")
	}
	order := "l.updated_at DESC, u.id DESC"
	switch {
	case filter.SortByPrice && filter.SortDesc:
		order = "l.amount DESC, u.id DESC"
	case filter.SortByPrice:
		order = "l.amount, u.id"
	case filter.SortByNum && filter.SortDesc:
		order = "u.num DESC, u.id DESC"
	case filter.SortByNum:
		order = "u.num, u.id"
	case filter.SortDesc:
		// The default order is already descending (recently listed first);
		// sort_desc flips it to ascending.
		order = "l.updated_at, u.id"
	}
	// A deleted account is pulled off the marketplace. The listing rows survive for
	// history, but a tombstone seller must never appear in the market, in its
	// counts, or be buyable.
	conditions = append(conditions, `NOT EXISTS (
SELECT 1 FROM users seller
WHERE seller.id = l.seller_peer_id AND seller.deleted_at IS NOT NULL
  AND l.seller_peer_type = 'user')`)
	// Count is the total matching set, independent of the page cursor appended
	// below; otherwise page 2 would report only the remaining rows.
	countWhere := strings.Join(conditions, " AND ")
	countArgs := append([]any(nil), args...)
	if filter.Offset != "" {
		parts := strings.Split(filter.Offset, ":")
		if len(parts) != 3 {
			return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
		}
		value, valueErr := strconv.ParseInt(parts[1], 10, 64)
		id, idErr := strconv.ParseInt(parts[2], 10, 64)
		if valueErr != nil || idErr != nil || value < 0 || id <= 0 {
			return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
		}
		// A reversed order walks the same key in the opposite direction, so the
		// keyset comparison flips with SortDesc while the prefix keeps naming the
		// sort column. The client repeats the same sort flags on the follow-up
		// request, and the next offset is rebuilt from the last row of this page.
		switch {
		case filter.SortByPrice && parts[0] == "p":
			p1, p2 := nextArg(value), nextArg(id)
			conditions = append(conditions, "(l.amount,u.id)"+keysetOp(filter.SortDesc)+"("+p1+","+p2+")")
		case filter.SortByNum && parts[0] == "n":
			p1, p2 := nextArg(value), nextArg(id)
			conditions = append(conditions, "(u.num,u.id)"+keysetOp(filter.SortDesc)+"("+p1+","+p2+")")
		case !filter.SortByPrice && !filter.SortByNum && parts[0] == "d":
			p1, p2 := nextArg(value), nextArg(id)
			// The default order is DESC, so the ascending (sort_desc) walk uses '>'.
			op := "<"
			if filter.SortDesc {
				op = ">"
			}
			conditions = append(conditions, "(l.updated_at,u.id)"+op+"("+p1+","+p2+")")
		default:
			return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
		}
	}
	where := strings.Join(conditions, " AND ")
	var total int
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM star_gift_listings l JOIN unique_star_gifts u ON u.id=l.unique_gift_id WHERE `+countWhere, countArgs...).Scan(&total); err != nil {
		return domain.StarGiftResalePage{}, fmt.Errorf("count resale star gifts: %w", err)
	}
	limitArg := nextArg(filter.Limit + 1)
	rows, err := s.db.Query(ctx, `SELECT u.id,l.amount,l.updated_at,u.num
FROM star_gift_listings l JOIN unique_star_gifts u ON u.id=l.unique_gift_id
WHERE `+where+` ORDER BY `+order+` LIMIT `+limitArg, args...)
	if err != nil {
		return domain.StarGiftResalePage{}, fmt.Errorf("list resale star gifts: %w", err)
	}
	defer rows.Close()
	type listedID struct {
		id, amount   int64
		updated, num int
	}
	listed := make([]listedID, 0, filter.Limit+1)
	ids := make([]int64, 0, filter.Limit+1)
	for rows.Next() {
		var item listedID
		if err := rows.Scan(&item.id, &item.amount, &item.updated, &item.num); err != nil {
			return domain.StarGiftResalePage{}, err
		}
		listed = append(listed, item)
		ids = append(ids, item.id)
	}
	if err := rows.Err(); err != nil {
		return domain.StarGiftResalePage{}, err
	}
	hasMore := len(listed) > filter.Limit
	if hasMore {
		listed, ids = listed[:filter.Limit], ids[:filter.Limit]
	}
	uniqueByID, err := NewStarGiftStore(s.db).UniqueByIDs(ctx, ids)
	if err != nil {
		return domain.StarGiftResalePage{}, err
	}
	var unlistedCount int
	if filter.WithUnlistedCount {
		unlistedConditions := []string{"NOT u.burned", "u.owner_address=''", "NOT EXISTS (SELECT 1 FROM star_gift_listings l WHERE l.unique_gift_id=u.id AND NOT l.suspended)"}
		unlistedArgs := []any{}
		if len(giftIDs) > 0 {
			unlistedArgs = append(unlistedArgs, giftIDs)
			unlistedConditions = append(unlistedConditions, "u.gift_id=ANY($"+strconv.Itoa(len(unlistedArgs))+"::bigint[])")
		}
		if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM unique_star_gifts u WHERE `+strings.Join(unlistedConditions, " AND "), unlistedArgs...).Scan(&unlistedCount); err != nil {
			return domain.StarGiftResalePage{}, fmt.Errorf("count unlisted star gifts: %w", err)
		}
	}
	page := domain.StarGiftResalePage{Count: total, UnlistedCount: unlistedCount, Gifts: make([]domain.UniqueStarGift, 0, len(ids))}
	for _, item := range listed {
		gift, ok := uniqueByID[item.id]
		if !ok {
			return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
		}
		page.Gifts = append(page.Gifts, gift)
	}
	if hasMore && len(listed) > 0 {
		last := listed[len(listed)-1]
		switch {
		case filter.SortByPrice:
			page.NextOffset = fmt.Sprintf("p:%d:%d", last.amount, last.id)
		case filter.SortByNum:
			page.NextOffset = fmt.Sprintf("n:%d:%d", last.num, last.id)
		default:
			page.NextOffset = fmt.Sprintf("d:%d:%d", last.updated, last.id)
		}
	}
	return page, nil
}

// listUnlistedStarGifts serves payments.getUnlistedStarGifts: collectible
// gifts with no active listing, ordered by unique id descending with a numeric
// id cursor.
func (s *StarGiftLifecycleStore) listUnlistedStarGifts(ctx context.Context, filter domain.StarGiftResaleFilter, giftIDs []int64) (domain.StarGiftResalePage, error) {
	if filter.Limit <= 0 || filter.Limit > domain.MaxSavedStarGiftsLimit || filter.GiftNum < 0 {
		return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
	}
	args := []any{}
	nextArg := func(value any) string {
		args = append(args, value)
		return "$" + strconv.Itoa(len(args))
	}
	conditions := []string{"NOT u.burned", "u.owner_address=''",
		"NOT EXISTS (SELECT 1 FROM star_gift_listings l WHERE l.unique_gift_id=u.id AND NOT l.suspended)"}
	if len(giftIDs) > 0 {
		conditions = append(conditions, "u.gift_id=ANY("+nextArg(giftIDs)+"::bigint[])")
	}
	if filter.GiftNum > 0 {
		conditions = append(conditions, "u.num="+nextArg(filter.GiftNum))
	}
	if filter.Offerable {
		conditions = append(conditions, "u.offer_min_stars>0")
	}
	if query := strings.TrimSpace(filter.Query); query != "" {
		pattern := "%" + escapeLike(query) + "%"
		conditions = append(conditions, "(u.title ILIKE "+nextArg(pattern)+` ESCAPE '\' OR u.slug ILIKE `+nextArg(pattern)+` ESCAPE '\')`)
	}
	if len(filter.ModelIDs) > 0 {
		conditions = append(conditions, "u.model_attribute_id IN (SELECT id FROM star_gift_collectible_models WHERE document_id=ANY("+nextArg(filter.ModelIDs)+"::bigint[]))")
	}
	if len(filter.PatternIDs) > 0 {
		conditions = append(conditions, "u.pattern_attribute_id IN (SELECT id FROM star_gift_collectible_patterns WHERE document_id=ANY("+nextArg(filter.PatternIDs)+"::bigint[]))")
	}
	if len(filter.BackdropIDs) > 0 {
		conditions = append(conditions, "u.backdrop_attribute_id IN (SELECT id FROM star_gift_collectible_backdrops WHERE backdrop_id::bigint=ANY("+nextArg(filter.BackdropIDs)+"::bigint[]))")
	}
	where := strings.Join(conditions, " AND ")
	var total int
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM unique_star_gifts u WHERE `+where, args...).Scan(&total); err != nil {
		return domain.StarGiftResalePage{}, fmt.Errorf("count unlisted star gifts: %w", err)
	}
	var cursor int64
	if filter.Offset != "" {
		parsed, err := strconv.ParseInt(filter.Offset, 10, 64)
		if err != nil || parsed <= 0 {
			return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
		}
		cursor = parsed
	}
	pageConditions := append([]string(nil), conditions...)
	pageArgs := append([]any(nil), args...)
	if cursor > 0 {
		pageArgs = append(pageArgs, cursor)
		pageConditions = append(pageConditions, "u.id<$"+strconv.Itoa(len(pageArgs)))
	}
	limitArg := "$" + strconv.Itoa(len(pageArgs)+1)
	pageArgs = append(pageArgs, filter.Limit+1)
	rows, err := s.db.Query(ctx, `SELECT u.id FROM unique_star_gifts u WHERE `+strings.Join(pageConditions, " AND ")+" ORDER BY u.id DESC LIMIT "+limitArg, pageArgs...)
	if err != nil {
		return domain.StarGiftResalePage{}, fmt.Errorf("list unlisted star gifts: %w", err)
	}
	defer rows.Close()
	ids := make([]int64, 0, filter.Limit+1)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return domain.StarGiftResalePage{}, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return domain.StarGiftResalePage{}, err
	}
	hasMore := len(ids) > filter.Limit
	if hasMore {
		ids = ids[:filter.Limit]
	}
	uniqueByID, err := NewStarGiftStore(s.db).UniqueByIDs(ctx, ids)
	if err != nil {
		return domain.StarGiftResalePage{}, err
	}
	page := domain.StarGiftResalePage{Count: total, Gifts: make([]domain.UniqueStarGift, 0, len(ids))}
	for _, id := range ids {
		gift, ok := uniqueByID[id]
		if !ok {
			return domain.StarGiftResalePage{}, domain.ErrStarGiftResaleUnavailable
		}
		page.Gifts = append(page.Gifts, gift)
	}
	if hasMore && len(ids) > 0 {
		page.NextOffset = strconv.FormatInt(ids[len(ids)-1], 10)
	}
	return page, nil
}

// keysetOp returns the row-comparison operator for an ascending (sort_desc
// false, '>') or descending (sort_desc true, '<') keyset walk.
func keysetOp(sortDesc bool) string {
	if sortDesc {
		return "<"
	}
	return ">"
}

func (s *StarGiftLifecycleStore) UniqueStarGiftValueInfo(ctx context.Context, uniqueGiftID int64) (domain.StarGiftValueInfo, error) {
	var out domain.StarGiftValueInfo
	var configuredCurrency string
	var configuredValue int64
	err := s.db.QueryRow(ctx, `
SELECT sg.gift_date, cr.stars, u.value_currency, u.value_amount, u.last_sale_date,
       COALESCE(CASE WHEN u.last_sale_currency='XTR' THEN u.last_sale_amount END,0),
       COALESCE((SELECT MIN(l.amount) FROM star_gift_listings l JOIN unique_star_gifts lu ON lu.id=l.unique_gift_id WHERE lu.gift_id=u.gift_id AND l.currency='XTR' AND NOT l.suspended
          AND l.amount <= $2 * (SELECT r.stars FROM star_gift_catalog_revisions r JOIN star_gift_catalog gc ON gc.active_revision_id=r.id WHERE gc.gift_id=lu.gift_id)),0),
       COALESCE((SELECT AVG(sa.amount)::bigint FROM star_gift_sales sa JOIN unique_star_gifts su ON su.id=sa.unique_gift_id WHERE su.gift_id=u.gift_id AND sa.currency='XTR'),0),
       (SELECT COUNT(*) FROM star_gift_listings l JOIN unique_star_gifts lu ON lu.id=l.unique_gift_id WHERE lu.gift_id=u.gift_id AND NOT l.suspended)
FROM unique_star_gifts u
JOIN peer_star_gifts sg ON sg.id=u.source_saved_gift_id
JOIN star_gift_catalog_revisions cr ON cr.id=sg.catalog_revision_id
WHERE u.id=$1`, uniqueGiftID, domain.StarGiftResaleFloorMultiple).Scan(&out.InitialSaleDate, &out.InitialSaleStars, &configuredCurrency,
		&configuredValue, &out.LastSaleDate, &out.LastSalePrice, &out.FloorPrice, &out.AveragePrice, &out.ListedCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.StarGiftValueInfo{}, domain.ErrStarGiftNotFound
	}
	if err != nil {
		return domain.StarGiftValueInfo{}, fmt.Errorf("star gift value info: %w", err)
	}
	// The self-hosted ledger has no FX oracle. One Star-cent is the explicit local
	// valuation unit unless an operator/provider has stored a real fiat estimate.
	out.Currency = "USD"
	out.InitialSalePrice = out.InitialSaleStars
	if configuredCurrency != "" && configuredValue > 0 {
		out.Currency, out.Value = configuredCurrency, configuredValue
	} else if out.LastSalePrice > 0 {
		out.Value = out.LastSalePrice
	} else if out.FloorPrice > 0 {
		out.Value = out.FloorPrice
	} else {
		out.Value = out.InitialSalePrice
	}
	out.ValueIsAverage = out.AveragePrice > 0 && out.LastSalePrice == 0
	return out, nil
}

func (s *StarGiftLifecycleStore) SetStarGiftListing(ctx context.Context, req domain.StarGiftListingRequest) (domain.UniqueStarGift, error) {
	if req.ActorUserID <= 0 || !req.Ref.Valid() || req.Date <= 0 || req.Amount != nil && !req.Amount.Valid() {
		return domain.UniqueStarGift{}, domain.ErrStarGiftResaleUnavailable
	}
	var uniqueID int64
	err := withTx(ctx, s.db, "set star gift listing", func(tx pgx.Tx) error {
		saved, err := lockSavedStarGiftForUpgrade(ctx, tx, req.Ref)
		if err != nil {
			return err
		}
		if !saved.LifecycleStatus.Live() || saved.UniqueGiftID == 0 || saved.CanResellAt > req.Date || saved.Owner != req.Ref.Owner {
			return domain.ErrStarGiftResaleUnavailable
		}
		if saved.Owner.Type == domain.PeerTypeUser && saved.Owner.ID != req.ActorUserID {
			return domain.ErrStarGiftOwnerInvalid
		}
		unique, found, err := NewStarGiftStore(tx).UniqueByID(ctx, saved.UniqueGiftID)
		if err != nil {
			return err
		}
		if !found || unique.Burned || unique.Owner != saved.Owner || unique.OwnerAddress != "" {
			return domain.ErrStarGiftResaleUnavailable
		}
		uniqueID = unique.ID
		if req.Amount == nil {
			if _, err := tx.Exec(ctx, `DELETE FROM star_gift_listings WHERE unique_gift_id=$1`, unique.ID); err != nil {
				return err
			}
		} else {
			if saved.Owner.Type == domain.PeerTypeUser {
				if err := rejectFrozenStarGiftSeller(ctx, tx, saved.Owner.ID); err != nil {
					return err
				}
			}
			if unique.ResaleTonOnly && req.Amount.Currency != domain.StarGiftCurrencyTON {
				return domain.ErrStarGiftResaleUnavailable
			}
			// A flat floor, not the cheapest current listing: a market-derived
			// floor only ratchets upward and locks sellers out of pricing below
			// whatever the first lister chose. resell_min_stars stays a display
			// of the lowest price (see updateStarGiftResaleProjection).
			if req.Amount.Currency == domain.StarGiftCurrencyStars && req.Amount.Amount < domain.MinStarGiftResaleStars {
				return domain.ErrStarGiftResaleUnavailable
			}
			_, err = tx.Exec(ctx, `INSERT INTO star_gift_listings(unique_gift_id,seller_peer_type,seller_peer_id,currency,amount,listed_at,updated_at)
VALUES($1,$2,$3,$4,$5,$6,$6)
ON CONFLICT(unique_gift_id) DO UPDATE SET currency=EXCLUDED.currency,amount=EXCLUDED.amount,updated_at=EXCLUDED.updated_at,version=star_gift_listings.version+1`,
				unique.ID, string(saved.Owner.Type), saved.Owner.ID, string(req.Amount.Currency), req.Amount.Amount, req.Date)
			if err != nil {
				return err
			}
		}
		return updateStarGiftResaleProjection(ctx, tx, unique.GiftID)
	})
	if err != nil {
		return domain.UniqueStarGift{}, err
	}
	unique, found, err := NewStarGiftStore(s.db).UniqueByID(ctx, uniqueID)
	if err != nil {
		return domain.UniqueStarGift{}, err
	}
	if !found {
		return domain.UniqueStarGift{}, domain.ErrStarGiftNotFound
	}
	return unique, nil
}

func (s *StarGiftLifecycleStore) TransferStarGift(ctx context.Context, req domain.StarGiftTransferRequest) (domain.StarGiftTransferResult, error) {
	if s == nil || s.messages == nil || req.ActorUserID <= 0 || !req.Ref.Valid() || !validLifecyclePeer(req.To) ||
		req.To == req.Ref.Owner || req.ChargeStars < 0 || req.Date <= 0 || strings.TrimSpace(req.CommandKey) == "" {
		return domain.StarGiftTransferResult{}, domain.ErrStarGiftTransferUnavailable
	}
	// A user message reference identifies one ownership occurrence even when a
	// gift makes several round trips during the same second. Retries carry the
	// original reference and therefore keep their original command key.
	if req.Ref.Owner.Type == domain.PeerTypeUser {
		req.CommandKey = fmt.Sprintf("%s:ref:%d:%d", strings.TrimSpace(req.CommandKey), req.Ref.Owner.ID, req.Ref.MsgID)
	} else {
		saved, found, err := NewStarGiftStore(s.db).GetByRef(ctx, req.Ref)
		if err != nil {
			return domain.StarGiftTransferResult{}, err
		}
		if found {
			req.CommandKey, err = s.resolveEpochCommandKey(ctx, req.ActorUserID, req.CommandKey, saved)
			if err != nil {
				return domain.StarGiftTransferResult{}, err
			}
		}
	}
	if req.To.Type != domain.PeerTypeUser {
		return s.transferStarGiftWithoutPrivateMessage(ctx, req)
	}
	messageReq := domain.SendPrivateTextRequest{
		SenderUserID: req.ActorUserID, RecipientUserID: req.To.ID,
		RandomID: lifecycleCommandRandomID("gift-transfer", req.ActorUserID, req.CommandKey), Date: req.Date,
		OriginAuthKeyID: req.OriginAuthKeyID, OriginSessionID: req.OriginSessionID, OriginUserID: req.ActorUserID,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
			Kind: domain.MessageServiceActionStarGiftUnique, StarGiftUnique: &domain.MessageStarGiftUniqueAction{Transferred: true, Saved: true},
		}},
	}
	var result domain.StarGiftTransferResult
	var sourceSaved domain.SavedStarGift
	hooks := privateSendTxHooks{
		before: func(ctx context.Context, tx pgx.Tx, send *domain.SendPrivateTextRequest) error {
			// Keep the recipient row lock until ownership and the message both commit.
			var active bool
			if err := tx.QueryRow(ctx, `SELECT deleted_at IS NULL FROM users WHERE id=$1 FOR SHARE`, req.To.ID).Scan(&active); err != nil {
				return err
			}
			if !active {
				return domain.ErrStarGiftTransferUnavailable
			}

			saved, unique, err := lockTransferableStarGift(ctx, tx, req.ActorUserID, req.Ref, req.Date)
			if err != nil {
				return err
			}
			if saved.TransferStars != req.ChargeStars {
				return domain.ErrStarGiftTransferUnavailable
			}
			if err := ensureNoStarGiftMarketConflict(ctx, tx, unique.ID); err != nil {
				return err
			}
			balance, err := s.debitLifecycleAmount(ctx, tx, req.ActorUserID,
				domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: req.ChargeStars},
				domain.StarsReasonGiftTransfer, req.To, req.Date, "Star gift transfer")
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE unique_star_gifts SET owner_peer_type=$2,owner_peer_id=$3,updated_at=now() WHERE id=$1`,
				unique.ID, string(req.To.Type), req.To.ID); err != nil {
				return err
			}
			if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
				return err
			}
			sourceSaved = saved
			unique.Owner = req.To
			saved.Owner = req.To
			result.Saved, result.Unique, result.Balance = saved, unique, balance
			send.Media.ServiceAction.StarGiftUnique = transferUniqueAction(unique, req.ActorUserID, req.To, saved)
			return nil
		},
		after: func(ctx context.Context, tx pgx.Tx, sent domain.SendPrivateTextResult) error {
			msgID := sent.RecipientMessage.ID
			if req.ActorUserID == req.To.ID {
				msgID = sent.SenderMessage.ID
			}
			if msgID <= 0 {
				return domain.ErrStarGiftTransferUnavailable
			}
			if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts SET owner_peer_type='user',owner_peer_id=$2,from_user_id=$3,
			 msg_id=$4,saved_id=0,upgrade_msg_id=$4,gift_date=$5,name_hidden=false,unsaved=$6,pinned_order=0,
			 can_transfer_at=0 WHERE id=$1`, result.Saved.ID, req.To.ID, req.ActorUserID, msgID, req.Date, req.RecipientUnsaved); err != nil {
				return err
			}
			if err := registerUserStarGiftMessageRef(ctx, tx, req.To.ID, msgID, result.Saved.ID, result.Unique.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO star_gift_transfer_commands(actor_user_id,command_key,unique_gift_id,
			 from_peer_type,from_peer_id,to_peer_type,to_peer_id,charge_stars,balance_after,created_at)
			 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, req.ActorUserID, strings.TrimSpace(req.CommandKey), result.Unique.ID,
				string(req.Ref.Owner.Type), req.Ref.Owner.ID, string(req.To.Type), req.To.ID, req.ChargeStars, result.Balance.Balance, req.Date); err != nil {
				return err
			}
			result.Saved.MsgID, result.Saved.SavedID, result.Saved.UpgradeMsgID, result.Saved.Date = msgID, 0, msgID, req.Date
			result.Saved.FromUserID = req.ActorUserID
			result.Saved.Unsaved = req.RecipientUnsaved
			if sourceSaved.Owner.Type == domain.PeerTypeUser {
				_, err := s.retireUserStarGiftMessagesTx(ctx, tx, sourceSaved, result.Unique, req.Date)
				return err
			}
			return nil
		},
	}
	sent, err := s.messages.sendPrivateTextWithHooks(ctx, messageReq, hooks)
	if err != nil {
		return domain.StarGiftTransferResult{}, err
	}
	result.Send, result.Duplicate = sent, sent.Duplicate
	if sent.Duplicate {
		return s.loadTransferReplay(ctx, req, sent)
	}
	return result, nil
}

func (s *StarGiftLifecycleStore) PurchaseResaleStarGift(ctx context.Context, req domain.StarGiftResalePurchaseRequest) (domain.StarGiftTransferResult, error) {
	if s == nil || s.messages == nil || req.BuyerUserID <= 0 || strings.TrimSpace(req.Slug) == "" ||
		!validLifecyclePeer(req.To) || !req.Amount.Valid() || req.FormID == 0 ||
		strings.TrimSpace(req.CommandKey) == "" || req.Date <= 0 {
		return domain.StarGiftTransferResult{}, domain.ErrStarGiftResaleUnavailable
	}
	unique, found, err := NewStarGiftStore(s.db).UniqueBySlug(ctx, req.Slug)
	if err != nil || !found {
		return domain.StarGiftTransferResult{}, domain.ErrStarGiftResaleUnavailable
	}
	seller := unique.Owner
	// As with a transfer: the purchase key is bound to the ownership epoch, otherwise buying the
	// same collectible after a round trip looks like a replay of the previous trade (same card, same
	// random_id) and goes through without transferring ownership. Compute it before the replay check
	// so that the check and the command record use the same key.
	current, currentFound, err := savedStarGiftByUniqueID(ctx, s.db, unique.ID)
	if err != nil {
		return domain.StarGiftTransferResult{}, err
	}
	if currentFound {
		req.CommandKey, err = s.resolveEpochCommandKey(ctx, req.BuyerUserID, req.CommandKey, current)
		if err != nil {
			return domain.StarGiftTransferResult{}, err
		}
	}
	var replayUniqueID, replayFromID, replayToID, replayAmount int64
	var replayFromType, replayToType, replayCurrency string
	replayErr := s.db.QueryRow(ctx, `SELECT t.unique_gift_id,t.from_peer_type,t.from_peer_id,t.to_peer_type,t.to_peer_id,
		s.currency,s.amount FROM star_gift_transfer_commands t
		JOIN star_gift_sales s ON s.command_key=t.command_key AND s.unique_gift_id=t.unique_gift_id
		WHERE t.actor_user_id=$1 AND t.command_key=$2`, req.BuyerUserID, strings.TrimSpace(req.CommandKey)).Scan(
		&replayUniqueID, &replayFromType, &replayFromID, &replayToType, &replayToID, &replayCurrency, &replayAmount)
	if replayErr == nil {
		if replayUniqueID != unique.ID || replayToType != string(req.To.Type) || replayToID != req.To.ID ||
			replayCurrency != string(req.Amount.Currency) || replayAmount != req.Amount.Amount {
			return domain.StarGiftTransferResult{}, domain.ErrStarGiftResaleUnavailable
		}
		seller = domain.Peer{Type: domain.PeerType(replayFromType), ID: replayFromID}
	} else if !errors.Is(replayErr, pgx.ErrNoRows) {
		return domain.StarGiftTransferResult{}, replayErr
	} else if !validLifecyclePeer(unique.Owner) || unique.Owner == req.To {
		return domain.StarGiftTransferResult{}, domain.ErrStarGiftResaleUnavailable
	}
	// The market only changes the owner: the gift is "sent" by the buyer, not the seller. Sending the
	// service message from the seller made the recipient see "the seller sent you a gift" instead of
	// "the buyer sent you a gift". The other paths (catalog purchase, transfer, auction, offer)
	// already send the message from whoever disposed of the gift.
	messageSenderID := req.BuyerUserID
	messageRecipientID := req.BuyerUserID
	if req.To.Type == domain.PeerTypeUser {
		messageRecipientID = req.To.ID
	}
	messageReq := domain.SendPrivateTextRequest{
		SenderUserID: messageSenderID, RecipientUserID: messageRecipientID,
		RandomID: lifecycleCommandRandomID("gift-resale", req.BuyerUserID, req.CommandKey), Date: req.Date,
		OriginAuthKeyID: req.OriginAuthKeyID, OriginSessionID: req.OriginSessionID, OriginUserID: req.BuyerUserID,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
			Kind: domain.MessageServiceActionStarGiftUnique, StarGiftUnique: &domain.MessageStarGiftUniqueAction{Transferred: true, Saved: true},
		}},
	}
	var result domain.StarGiftTransferResult
	var commissionAmount int64
	var sourceSaved domain.SavedStarGift
	hooks := privateSendTxHooks{
		before: func(ctx context.Context, tx pgx.Tx, send *domain.SendPrivateTextRequest) error {
			var listingCurrency, sellerType string
			var listingAmount, sellerID, uniqueID int64
			var sellerFrozen bool
			// suspended filters out a listing taken off sale by the seller's freeze, while frozen in
			// the same SELECT is an independent ban on buying from a frozen seller (a read snapshot
			// with no locks, so it does not change the lock-acquisition order in this transaction).
			// deleted is the deletion-side twin of frozen: a tombstone seller is
			// pulled off the marketplace exactly like a frozen one, so a listing
			// that slipped through before the deletion cannot be bought.
			if err := tx.QueryRow(ctx, `SELECT l.currency,l.amount,l.seller_peer_type,l.seller_peer_id,u.id,
			 l.seller_peer_type='user' AND EXISTS(SELECT 1 FROM account_restrictions r WHERE r.user_id=l.seller_peer_id AND r.frozen)
			 FROM star_gift_listings l JOIN unique_star_gifts u ON u.id=l.unique_gift_id
			 WHERE lower(u.slug)=lower($1) AND NOT l.suspended
			 AND NOT EXISTS (SELECT 1 FROM users su WHERE l.seller_peer_type='user' AND su.id=l.seller_peer_id AND su.deleted_at IS NOT NULL)
			 FOR UPDATE OF l,u`, strings.TrimSpace(req.Slug)).Scan(
				&listingCurrency, &listingAmount, &sellerType, &sellerID, &uniqueID, &sellerFrozen); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return domain.ErrStarGiftResaleUnavailable
				}
				return err
			}
			if sellerFrozen || sellerType != string(seller.Type) || sellerID != seller.ID ||
				listingCurrency != string(req.Amount.Currency) || listingAmount != req.Amount.Amount {
				return domain.ErrStarGiftResaleUnavailable
			}
			saved, found, err := lockSavedStarGiftByUniqueID(ctx, tx, uniqueID)
			if err != nil || !found || !saved.LifecycleStatus.Live() || saved.Owner != seller {
				return domain.ErrStarGiftResaleUnavailable
			}
			gift, found, err := NewStarGiftStore(tx).UniqueByID(ctx, uniqueID)
			if err != nil || !found || gift.Burned || gift.Owner != saved.Owner {
				return domain.ErrStarGiftResaleUnavailable
			}
			balance, err := s.debitLifecycleAmount(ctx, tx, req.BuyerUserID, req.Amount, domain.StarsReasonGiftResale,
				saved.Owner, req.Date, "Collectible gift purchase")
			if err != nil {
				return err
			}
			if _, commission, err := s.creditPeerLifecycleAmount(ctx, tx, seller, req.BuyerUserID, req.Amount,
				domain.StarsReasonGiftResale, domain.Peer{Type: domain.PeerTypeUser, ID: req.BuyerUserID},
				gift.ID, req.Date, "Collectible gift sale"); err != nil {
				return err
			} else {
				commissionAmount = commission
			}
			if err := s.refundPendingStarGiftOffers(ctx, tx, uniqueID, req.Date, "listing purchased"); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM star_gift_listings WHERE unique_gift_id=$1`, uniqueID); err != nil {
				return err
			}
			if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE unique_star_gifts SET owner_peer_type=$2,owner_peer_id=$3,
			 last_sale_date=$4,last_sale_currency=$5,last_sale_amount=$6,updated_at=now() WHERE id=$1`,
				uniqueID, string(req.To.Type), req.To.ID, req.Date, listingCurrency, listingAmount); err != nil {
				return err
			}
			gift.Owner = req.To
			gift.ResellAmount = nil
			gift.LastSaleDate = req.Date
			gift.LastSaleAmount = &domain.StarGiftAmount{Currency: req.Amount.Currency, Amount: req.Amount.Amount}
			sourceSaved = saved
			saved.Owner = req.To
			if req.To.Type == domain.PeerTypeChannel {
				saved.MsgID, saved.SavedID = 0, saved.ID
			}
			result.Saved, result.Unique, result.Balance = saved, gift, balance
			send.Media.ServiceAction.StarGiftUnique = transferUniqueAction(gift, messageSenderID, req.To, saved)
			resaleAmount := req.Amount
			send.Media.ServiceAction.StarGiftUnique.ResaleAmount = &resaleAmount
			return nil
		},
		after: func(ctx context.Context, tx pgx.Tx, sent domain.SendPrivateTextResult) error {
			msgID, savedID := sent.RecipientMessage.ID, int64(0)
			if req.To.Type == domain.PeerTypeChannel {
				msgID, savedID = 0, result.Saved.ID
			} else if msgID <= 0 {
				// Buying for oneself: the service message lives only in the buyer's Saved Messages,
				// with no copy in their own incoming box.
				msgID = sent.SenderMessage.ID
			}
			if req.To.Type == domain.PeerTypeUser && msgID <= 0 {
				return domain.ErrStarGiftResaleUnavailable
			}
			if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts SET owner_peer_type=$2,owner_peer_id=$3,from_user_id=$4,
			 msg_id=$5,saved_id=$6,upgrade_msg_id=$5,gift_date=$7,name_hidden=false,unsaved=$8,pinned_order=0,can_transfer_at=0
			 WHERE id=$1`, result.Saved.ID, string(req.To.Type), req.To.ID, messageSenderID, msgID, savedID, req.Date,
				req.To.Type == domain.PeerTypeUser && req.RecipientUnsaved); err != nil {
				return err
			}
			result.Saved.Unsaved = req.To.Type == domain.PeerTypeUser && req.RecipientUnsaved
			if req.To.Type == domain.PeerTypeUser {
				if err := registerUserStarGiftMessageRef(ctx, tx, req.To.ID, msgID, result.Saved.ID, result.Unique.ID); err != nil {
					return err
				}
			} else {
				notificationMessageID := sent.RecipientMessage.ID
				if notificationMessageID <= 0 {
					// The gift was bought into a channel: the notification lives in the buyer's box,
					// which coincides with the sender's box.
					notificationMessageID = sent.SenderMessage.ID
				}
				if notificationMessageID <= 0 {
					return fmt.Errorf("channel resale notification missing buyer box")
				}
				if err := registerViewerStarGiftMessageRef(ctx, tx, req.BuyerUserID, notificationMessageID,
					result.Saved.ID, req.To, result.Unique.ID); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO star_gift_sales(unique_gift_id,seller_peer_type,seller_peer_id,
			 buyer_peer_type,buyer_peer_id,currency,amount,commission_amount,sold_at,command_key)
			 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, result.Unique.ID, string(seller.Type), seller.ID,
				string(req.To.Type), req.To.ID, string(req.Amount.Currency), req.Amount.Amount, commissionAmount,
				req.Date, strings.TrimSpace(req.CommandKey)); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO star_gift_transfer_commands(actor_user_id,command_key,unique_gift_id,
			 from_peer_type,from_peer_id,to_peer_type,to_peer_id,charge_stars,balance_after,created_at)
			 VALUES($1,$2,$3,$4,$5,$6,$7,0,$8,$9)`, req.BuyerUserID, strings.TrimSpace(req.CommandKey),
				result.Unique.ID, string(seller.Type), seller.ID, string(req.To.Type), req.To.ID, result.Balance.Balance, req.Date); err != nil {
				return err
			}
			if req.To.Type == domain.PeerTypeChannel {
				action := domain.ChannelMessageAction{Type: domain.ChannelActionStarGiftUnique,
					StarGiftUnique: transferUniqueAction(result.Unique, messageSenderID, req.To, result.Saved)}
				if err := NewChannelStore(tx).appendStarGiftAdminLogTx(ctx, tx, req.To.ID, req.BuyerUserID,
					result.Saved.ID, req.Date, action); err != nil {
					return err
				}
			}
			result.Saved.MsgID, result.Saved.SavedID, result.Saved.UpgradeMsgID, result.Saved.Date = msgID, savedID, msgID, req.Date
			result.Saved.FromUserID = messageSenderID
			if sourceSaved.Owner.Type == domain.PeerTypeUser {
				if _, err := s.retireUserStarGiftMessagesTx(ctx, tx, sourceSaved, result.Unique, req.Date); err != nil {
					return err
				}
			}
			return updateStarGiftResaleProjection(ctx, tx, result.Unique.GiftID)
		},
	}
	sent, err := s.messages.sendPrivateTextWithHooks(ctx, messageReq, hooks)
	if err != nil {
		return domain.StarGiftTransferResult{}, err
	}
	result.Send, result.Duplicate = sent, sent.Duplicate
	if sent.Duplicate {
		return s.loadTransferReplay(ctx, domain.StarGiftTransferRequest{ActorUserID: req.BuyerUserID, CommandKey: req.CommandKey}, sent)
	}
	return result, nil
}

func lockSavedStarGiftByUniqueID(ctx context.Context, tx pgx.Tx, uniqueID int64) (domain.SavedStarGift, bool, error) {
	row := tx.QueryRow(ctx, `SELECT p.id,p.owner_peer_type,p.owner_peer_id,p.from_user_id,p.gift_id,p.catalog_revision_id,
	 p.msg_id,p.saved_id,p.gift_date,p.name_hidden,p.unsaved,p.converted,p.convert_stars,p.prepaid_upgrade_stars,p.prepaid_upgrade_hash,p.gift_num,p.paid_stars,
	 p.lifecycle_status,p.transfer_stars,p.can_export_at,p.can_transfer_at,p.can_resell_at,p.drop_original_details_stars,p.can_craft_at,
	 p.message,p.message_entities::text,COALESCE(p.unique_gift_id,0),p.upgrade_msg_id,p.pinned_order,
	 COALESCE((SELECT array_agg(i.collection_id ORDER BY c.sort_order,i.collection_id) FROM star_gift_collection_items i
	 JOIN star_gift_collections c ON c.collection_id=i.collection_id WHERE i.saved_gift_id=p.id),ARRAY[]::integer[])
	 FROM peer_star_gifts p WHERE p.unique_gift_id=$1 FOR UPDATE`, uniqueID)
	saved, err := scanSavedStarGift(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SavedStarGift{}, false, nil
	}
	return saved, err == nil, err
}

func (s *StarGiftLifecycleStore) refundPendingStarGiftOffers(ctx context.Context, tx pgx.Tx, uniqueID int64, date int, reason string) error {
	rows, err := tx.Query(ctx, `SELECT id,buyer_user_id,currency,amount,owner_peer_type,owner_peer_id,onchain
	 FROM star_gift_offers WHERE unique_gift_id=$1 AND status='pending' FOR UPDATE`, uniqueID)
	if err != nil {
		return err
	}
	type pending struct {
		id, buyer, amount, ownerID int64
		currency, ownerType        string
		onchain                    bool
	}
	items := make([]pending, 0)
	for rows.Next() {
		var item pending
		if err := rows.Scan(&item.id, &item.buyer, &item.currency, &item.amount, &item.ownerType, &item.ownerID, &item.onchain); err != nil {
			rows.Close()
			return err
		}
		items = append(items, item)
	}
	rows.Close()
	for _, item := range items {
		// An on-chain offer never debited an internal balance, so it must not be
		// refunded; only close the row.
		if !item.onchain {
			if err := s.creditLifecycleAmount(ctx, tx, item.buyer, domain.StarGiftAmount{Currency: domain.StarGiftCurrency(item.currency), Amount: item.amount},
				domain.StarsReasonGiftOffer, domain.Peer{Type: domain.PeerType(item.ownerType), ID: item.ownerID}, date, "Gift offer refund"); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE star_gift_offers SET status='cancelled',resolved_at=$2 WHERE id=$1`, item.id, date); err != nil {
			return err
		}
	}
	_ = reason
	return nil
}

func (s *StarGiftLifecycleStore) SendStarGiftOffer(ctx context.Context, req domain.StarGiftOfferRequest) (domain.StarGiftOfferResult, error) {
	if s == nil || s.messages == nil || req.BuyerUserID <= 0 || req.Owner.Type != domain.PeerTypeUser ||
		req.Owner.ID <= 0 || req.Owner.ID == req.BuyerUserID || strings.TrimSpace(req.Slug) == "" ||
		!req.Price.Valid() || !validStarGiftOfferDuration(req.Duration) || req.RandomID == 0 || req.Date <= 0 {
		return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
	}
	if err := s.expireStarGiftOffers(ctx, req.Date); err != nil {
		return domain.StarGiftOfferResult{}, err
	}
	unique, found, err := NewStarGiftStore(s.db).UniqueBySlug(ctx, req.Slug)
	if err != nil || !found || unique.Owner != req.Owner || unique.Burned || unique.OwnerAddress != "" || unique.OfferMinStars <= 0 {
		return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
	}
	messageReq := domain.SendPrivateTextRequest{
		SenderUserID: req.BuyerUserID, RecipientUserID: req.Owner.ID, RandomID: req.RandomID, Date: req.Date,
		OriginAuthKeyID: req.OriginAuthKeyID, OriginSessionID: req.OriginSessionID, OriginUserID: req.BuyerUserID,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
			Kind: domain.MessageServiceActionStarGiftOffer, StarGiftOffer: &domain.MessageStarGiftOfferAction{
				Gift: unique, Price: req.Price, ExpiresAt: req.Date + req.Duration,
			},
		}},
	}
	var result domain.StarGiftOfferResult
	hooks := privateSendTxHooks{
		before: func(ctx context.Context, tx pgx.Tx, send *domain.SendPrivateTextRequest) error {
			// Serialize a new pending offer with Craft/transfer/export, all of
			// which close market claims before changing the gift lifecycle.
			if _, err := tx.Exec(ctx, `SELECT id FROM unique_star_gifts WHERE id=$1 FOR UPDATE`, unique.ID); err != nil {
				return err
			}
			gift, found, err := NewStarGiftStore(tx).UniqueByID(ctx, unique.ID)
			if err != nil || !found || gift.Owner != req.Owner || gift.Burned || gift.OwnerAddress != "" || gift.OfferMinStars <= 0 {
				return domain.ErrStarGiftOfferInvalid
			}
			// Collectibles of a deleted/frozen account can no longer be ordered: both are delivered to
			// other users as a deleted tombstone, but the unique row and the account restriction remain,
			// and the market should not stay open to buyers. FOR SHARE is mutually exclusive with the
			// deletion transaction's FOR UPDATE on the users row, avoiding a TOCTOU between ordering and deletion.
			var activeOwner bool
			if err := tx.QueryRow(ctx, `SELECT deleted_at IS NULL FROM users WHERE id=$1 FOR SHARE`, req.Owner.ID).Scan(&activeOwner); err != nil {
				return err
			}
			if !activeOwner {
				return domain.ErrStarGiftOfferInvalid
			}
			var ownerFrozen bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM account_restrictions WHERE user_id=$1 AND frozen)`, req.Owner.ID).Scan(&ownerFrozen); err != nil {
				return err
			}
			if ownerFrozen {
				return domain.ErrStarGiftOfferInvalid
			}
			if req.Price.Currency == domain.StarGiftCurrencyStars && gift.OfferMinStars > 0 && req.Price.Amount < int64(gift.OfferMinStars) {
				return domain.ErrStarGiftOfferInvalid
			}
			balance, err := s.debitLifecycleAmount(ctx, tx, req.BuyerUserID, req.Price, domain.StarsReasonGiftOffer,
				req.Owner, req.Date, "Collectible gift offer")
			if err != nil {
				return err
			}
			var offerID int64
			if err := tx.QueryRow(ctx, `INSERT INTO star_gift_offers(buyer_user_id,owner_peer_type,owner_peer_id,
			 unique_gift_id,currency,amount,random_id,created_at,expires_at,balance_after)
			 VALUES($1,'user',$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`, req.BuyerUserID, req.Owner.ID,
				gift.ID, string(req.Price.Currency), req.Price.Amount, req.RandomID, req.Date, req.Date+req.Duration, balance.Balance).Scan(&offerID); err != nil {
				return err
			}
			result.Offer = domain.StarGiftOffer{ID: offerID, BuyerUserID: req.BuyerUserID, Owner: req.Owner,
				UniqueGiftID: gift.ID, Price: req.Price, RandomID: req.RandomID, Status: "pending",
				CreatedAt: req.Date, ExpiresAt: req.Date + req.Duration, Gift: gift}
			result.Balance = balance
			send.Media.ServiceAction.StarGiftOffer.Gift = gift
			return nil
		},
		after: func(ctx context.Context, tx pgx.Tx, sent domain.SendPrivateTextResult) error {
			ownerMsgID := sent.RecipientMessage.ID
			buyerMsgID := sent.SenderMessage.ID
			if _, err := tx.Exec(ctx, `UPDATE star_gift_offers SET offer_msg_id=$2,buyer_msg_id=$3 WHERE id=$1`, result.Offer.ID, ownerMsgID, buyerMsgID); err != nil {
				return err
			}
			result.Offer.OfferMsgID, result.Offer.BuyerMsgID = ownerMsgID, buyerMsgID
			return nil
		},
	}
	sent, err := s.messages.sendPrivateTextWithHooks(ctx, messageReq, hooks)
	if err != nil {
		return domain.StarGiftOfferResult{}, err
	}
	result.Send, result.Duplicate = sent, sent.Duplicate
	if sent.Duplicate {
		return s.loadOfferByBuyerRandom(ctx, req.BuyerUserID, req.RandomID, sent)
	}
	return result, nil
}

// SendStarGiftOnchainOffer announces a Layer 234 on-chain marketplace offer as a
// messageActionStarGiftOnchainOffer service message so the client learns its
// message id. There is no Stars escrow: the offer value moves on-chain.
func (s *StarGiftLifecycleStore) SendStarGiftOnchainOffer(ctx context.Context, req domain.StarGiftOfferRequest) (domain.StarGiftOfferResult, error) {
	if s == nil || s.messages == nil || req.BuyerUserID <= 0 || req.Owner.Type != domain.PeerTypeUser ||
		req.Owner.ID <= 0 || req.Owner.ID == req.BuyerUserID || strings.TrimSpace(req.Slug) == "" ||
		req.Price.Currency != domain.StarGiftCurrencyTON || req.Price.Amount <= 0 ||
		req.Duration <= 0 || req.RandomID == 0 || req.OfferID <= 0 ||
		strings.TrimSpace(req.OfferAddress) == "" || req.Date <= 0 {
		return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
	}
	if err := s.expireStarGiftOffers(ctx, req.Date); err != nil {
		return domain.StarGiftOfferResult{}, err
	}
	unique, found, err := NewStarGiftStore(s.db).UniqueBySlug(ctx, req.Slug)
	if err != nil || !found || unique.Burned || unique.GiftAddress == "" || unique.OwnerAddress == "" {
		return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
	}
	expiresAt := req.Date + req.Duration
	messageReq := domain.SendPrivateTextRequest{
		SenderUserID: req.BuyerUserID, RecipientUserID: req.Owner.ID, RandomID: req.RandomID, Date: req.Date,
		OriginAuthKeyID: req.OriginAuthKeyID, OriginSessionID: req.OriginSessionID, OriginUserID: req.BuyerUserID,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
			Kind: domain.MessageServiceActionStarGiftOnchainOffer,
			StarGiftOnchainOffer: &domain.MessageStarGiftOnchainOfferAction{
				Gift: unique, OfferID: req.OfferID, Amount: req.Price.Amount, ExpiresAt: expiresAt,
				OfferAddress: req.OfferAddress, Buyer: true,
			},
		}},
	}
	var result domain.StarGiftOfferResult
	hooks := privateSendTxHooks{
		before: func(ctx context.Context, tx pgx.Tx, send *domain.SendPrivateTextRequest) error {
			if _, err := tx.Exec(ctx, `SELECT id FROM unique_star_gifts WHERE id=$1 FOR UPDATE`, unique.ID); err != nil {
				return err
			}
			gift, found, err := NewStarGiftStore(tx).UniqueByID(ctx, unique.ID)
			if err != nil || !found || gift.Burned || gift.GiftAddress == "" || gift.OwnerAddress == "" {
				return domain.ErrStarGiftOfferInvalid
			}
			var activeOwner bool
			if err := tx.QueryRow(ctx, `SELECT deleted_at IS NULL FROM users WHERE id=$1 FOR SHARE`, req.Owner.ID).Scan(&activeOwner); err != nil {
				return err
			}
			if !activeOwner {
				return domain.ErrStarGiftOfferInvalid
			}
			var offerID int64
			if err := tx.QueryRow(ctx, `INSERT INTO star_gift_offers(buyer_user_id,owner_peer_type,owner_peer_id,
			 unique_gift_id,currency,amount,random_id,created_at,expires_at,balance_after,onchain)
			 VALUES($1,'user',$2,$3,$4,$5,$6,$7,$8,0,true) RETURNING id`, req.BuyerUserID, req.Owner.ID,
				gift.ID, string(req.Price.Currency), req.Price.Amount, req.RandomID, req.Date, expiresAt).Scan(&offerID); err != nil {
				return err
			}
			result.Offer = domain.StarGiftOffer{ID: offerID, BuyerUserID: req.BuyerUserID, Owner: req.Owner,
				UniqueGiftID: gift.ID, Price: req.Price, RandomID: req.RandomID, Status: "pending",
				CreatedAt: req.Date, ExpiresAt: expiresAt, Gift: gift, Onchain: true,
				OfferID: req.OfferID, OfferAddress: req.OfferAddress}
			send.Media.ServiceAction.StarGiftOnchainOffer.Gift = gift
			return nil
		},
		after: func(ctx context.Context, tx pgx.Tx, sent domain.SendPrivateTextResult) error {
			ownerMsgID := sent.RecipientMessage.ID
			buyerMsgID := sent.SenderMessage.ID
			if _, err := tx.Exec(ctx, `UPDATE star_gift_offers SET offer_msg_id=$2,buyer_msg_id=$3 WHERE id=$1`, result.Offer.ID, ownerMsgID, buyerMsgID); err != nil {
				return err
			}
			result.Offer.OfferMsgID, result.Offer.BuyerMsgID = ownerMsgID, buyerMsgID
			return nil
		},
	}
	sent, err := s.messages.sendPrivateTextWithHooks(ctx, messageReq, hooks)
	if err != nil {
		return domain.StarGiftOfferResult{}, err
	}
	result.Send, result.Duplicate = sent, sent.Duplicate
	return result, nil
}

// ResolveStarGiftOnchainOffer looks up an on-chain offer by the message id the
// buyer and seller hold. Offer id == random id (the RPC sets it) and the offer
// address is the deployment's configured marketplace. Only an on-chain row is
// touched, and either participant may resolve it: the seller accepts/declines,
// the buyer cancels.
//
// Accept and cancel return a transaction the client still has to sign, so they
// are read-only here: the row stays pending and the operation is retryable.
// Only a decline (no signing step) advances the row, so a plain Stars offer can
// never be flipped to accepted by this path.
func (s *StarGiftLifecycleStore) ResolveStarGiftOnchainOffer(ctx context.Context, req domain.StarGiftResolveOfferRequest) (domain.StarGiftOfferResult, error) {
	actor := req.ActorUserID
	if actor == 0 {
		actor = req.OwnerUserID
	}
	if s == nil || s.db == nil || actor <= 0 || req.OfferMsgID <= 0 || req.Date <= 0 {
		return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
	}
	if err := s.expireStarGiftOffers(ctx, req.Date); err != nil {
		return domain.StarGiftOfferResult{}, err
	}
	// Either participant may resolve: the seller (owner_peer_id) for
	// accept/decline, the buyer (buyer_user_id) for cancel.
	offer, err := scanStarGiftOffer(s.db.QueryRow(ctx, `SELECT id,buyer_user_id,owner_peer_type,owner_peer_id,unique_gift_id,
	 currency,amount,random_id,offer_msg_id,buyer_msg_id,status,created_at,expires_at,resolved_at,balance_after
	 FROM star_gift_offers WHERE offer_msg_id=$2 AND onchain
	 AND (owner_peer_type='user' AND owner_peer_id=$1 OR buyer_user_id=$1)`, actor, req.OfferMsgID))
	if err != nil || offer.Status != "pending" {
		return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferExpired
	}
	// A decline is the seller's decision; the buyer (who only matched via
	// buyer_user_id) must not be able to put the offer into a terminal state the
	// chain does not know about.
	if req.Decline && !(offer.Owner.Type == domain.PeerTypeUser && offer.Owner.ID == actor) {
		return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
	}
	gift, found, err := NewStarGiftStore(s.db).UniqueByID(ctx, offer.UniqueGiftID)
	if err != nil || !found {
		return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
	}
	offer.Gift = gift
	offer.Onchain = true
	offer.OfferID = offer.RandomID
	// A decline is a terminal server-side state and needs no signed transaction,
	// so it advances the row. Accept/cancel stay read-only and retryable.
	if req.Decline {
		if _, err := s.db.Exec(ctx, `UPDATE star_gift_offers SET status='declined',resolved_at=$2 WHERE id=$1 AND status='pending'`, offer.ID, req.Date); err != nil {
			return domain.StarGiftOfferResult{}, err
		}
		offer.Status, offer.ResolvedAt = "declined", req.Date
	}
	return domain.StarGiftOfferResult{Offer: offer}, nil
}

func validStarGiftOfferDuration(duration int) bool {
	switch duration {
	case 120, 21600, 43200, 86400, 129600, 172800, 259200:
		return true
	default:
		return false
	}
}

func (s *StarGiftLifecycleStore) loadOfferByBuyerRandom(ctx context.Context, buyerUserID, randomID int64, sent domain.SendPrivateTextResult) (domain.StarGiftOfferResult, error) {
	offer, err := scanStarGiftOffer(s.db.QueryRow(ctx, `SELECT id,buyer_user_id,owner_peer_type,owner_peer_id,unique_gift_id,
	 currency,amount,random_id,offer_msg_id,buyer_msg_id,status,created_at,expires_at,resolved_at,balance_after
	 FROM star_gift_offers WHERE buyer_user_id=$1 AND random_id=$2`, buyerUserID, randomID))
	if err != nil {
		return domain.StarGiftOfferResult{}, err
	}
	gift, found, err := NewStarGiftStore(s.db).UniqueByID(ctx, offer.UniqueGiftID)
	if err != nil || !found {
		return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
	}
	offer.Gift = gift
	var balance int64
	if offer.Price.Currency == domain.StarGiftCurrencyTON {
		_ = s.db.QueryRow(ctx, `SELECT balance_nanoton FROM ton_balances WHERE user_id=$1`, buyerUserID).Scan(&balance)
	} else {
		_ = s.db.QueryRow(ctx, `SELECT balance FROM stars_balances WHERE user_id=$1`, buyerUserID).Scan(&balance)
	}
	return domain.StarGiftOfferResult{Offer: offer, Balance: domain.StarsBalance{UserID: buyerUserID, Balance: balance}, Send: sent, Duplicate: true}, nil
}

func scanStarGiftOffer(row rowScanner) (domain.StarGiftOffer, error) {
	var offer domain.StarGiftOffer
	var ownerType, currency string
	if err := row.Scan(&offer.ID, &offer.BuyerUserID, &ownerType, &offer.Owner.ID, &offer.UniqueGiftID,
		&currency, &offer.Price.Amount, &offer.RandomID, &offer.OfferMsgID, &offer.BuyerMsgID,
		&offer.Status, &offer.CreatedAt, &offer.ExpiresAt, &offer.ResolvedAt, new(int64)); err != nil {
		return domain.StarGiftOffer{}, err
	}
	offer.Owner.Type = domain.PeerType(ownerType)
	offer.Price.Currency = domain.StarGiftCurrency(currency)
	return offer, nil
}

func (s *StarGiftLifecycleStore) ResolveStarGiftOffer(ctx context.Context, req domain.StarGiftResolveOfferRequest) (domain.StarGiftOfferResult, error) {
	if s == nil || s.messages == nil || req.OwnerUserID <= 0 || req.OfferMsgID <= 0 || req.Date <= 0 {
		return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
	}
	if err := s.expireStarGiftOffers(ctx, req.Date); err != nil {
		return domain.StarGiftOfferResult{}, err
	}
	offer, err := scanStarGiftOffer(s.db.QueryRow(ctx, `SELECT id,buyer_user_id,owner_peer_type,owner_peer_id,unique_gift_id,
	 currency,amount,random_id,offer_msg_id,buyer_msg_id,status,created_at,expires_at,resolved_at,balance_after
	 FROM star_gift_offers WHERE owner_peer_type='user' AND owner_peer_id=$1 AND offer_msg_id=$2`, req.OwnerUserID, req.OfferMsgID))
	if err != nil || offer.Status != "pending" || offer.ExpiresAt <= req.Date {
		return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferExpired
	}
	gift, found, err := NewStarGiftStore(s.db).UniqueByID(ctx, offer.UniqueGiftID)
	if err != nil || !found {
		return domain.StarGiftOfferResult{}, domain.ErrStarGiftOfferInvalid
	}
	offer.Gift = gift
	actionKind := domain.MessageServiceActionStarGiftUnique
	action := &domain.MessageServiceAction{Kind: actionKind, StarGiftUnique: &domain.MessageStarGiftUniqueAction{
		Gift: gift, FromUserID: req.OwnerUserID,
		Transferred: true, FromOffer: true, Saved: true,
	}}
	if req.Decline {
		action = &domain.MessageServiceAction{Kind: domain.MessageServiceActionStarGiftOfferDeclined,
			StarGiftOfferDeclined: &domain.MessageStarGiftOfferDeclinedAction{Gift: gift, Price: offer.Price}}
	}
	messageReq := domain.SendPrivateTextRequest{SenderUserID: req.OwnerUserID, RecipientUserID: offer.BuyerUserID,
		RandomID: lifecycleCommandRandomID("resolve-offer", offer.ID, req.Decline), Date: req.Date,
		OriginAuthKeyID: req.OriginAuthKeyID, OriginSessionID: req.OriginSessionID, OriginUserID: req.OwnerUserID,
		Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: action}}
	var result domain.StarGiftOfferResult
	var commissionAmount int64
	var sourceSaved domain.SavedStarGift
	hooks := privateSendTxHooks{
		before: func(ctx context.Context, tx pgx.Tx, send *domain.SendPrivateTextRequest) error {
			locked, err := scanStarGiftOffer(tx.QueryRow(ctx, `SELECT id,buyer_user_id,owner_peer_type,owner_peer_id,unique_gift_id,
			 currency,amount,random_id,offer_msg_id,buyer_msg_id,status,created_at,expires_at,resolved_at,balance_after
			 FROM star_gift_offers WHERE id=$1 FOR UPDATE`, offer.ID))
			if err != nil || locked.Status != "pending" || locked.ExpiresAt <= req.Date {
				return domain.ErrStarGiftOfferExpired
			}
			locked.Gift = gift
			if req.Decline {
				if err := s.creditLifecycleAmount(ctx, tx, locked.BuyerUserID, locked.Price, domain.StarsReasonGiftOffer,
					locked.Owner, req.Date, "Gift offer refund"); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `UPDATE star_gift_offers SET status='declined',resolved_at=$2,resolution_notified=true WHERE id=$1`, locked.ID, req.Date); err != nil {
					return err
				}
				locked.Status, locked.ResolvedAt = "declined", req.Date
				result.Offer = locked
				return nil
			}
			saved, found, err := lockSavedStarGiftByUniqueID(ctx, tx, locked.UniqueGiftID)
			if err != nil || !found || saved.Owner != locked.Owner || !saved.LifecycleStatus.Live() {
				return domain.ErrStarGiftOfferInvalid
			}
			current, found, err := NewStarGiftStore(tx).UniqueByID(ctx, locked.UniqueGiftID)
			if err != nil || !found || current.Owner != locked.Owner || current.Burned || current.OwnerAddress != "" {
				return domain.ErrStarGiftOfferInvalid
			}
			if _, commission, err := s.creditPeerLifecycleAmount(ctx, tx, locked.Owner, req.OwnerUserID, locked.Price,
				domain.StarsReasonGiftOffer, domain.Peer{Type: domain.PeerTypeUser, ID: locked.BuyerUserID},
				current.ID, req.Date, "Accepted gift offer"); err != nil {
				return err
			} else {
				commissionAmount = commission
			}
			if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM star_gift_listings WHERE unique_gift_id=$1`, current.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE unique_star_gifts SET owner_peer_type='user',owner_peer_id=$2,
			 last_sale_date=$3,last_sale_currency=$4,last_sale_amount=$5,updated_at=now() WHERE id=$1`, current.ID,
				locked.BuyerUserID, req.Date, string(locked.Price.Currency), locked.Price.Amount); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE star_gift_offers SET status='accepted',resolved_at=$2,resolution_notified=true WHERE id=$1`, locked.ID, req.Date); err != nil {
				return err
			}
			if err := s.refundPendingStarGiftOffersExcept(ctx, tx, current.ID, locked.ID, req.Date); err != nil {
				return err
			}
			current.Owner = domain.Peer{Type: domain.PeerTypeUser, ID: locked.BuyerUserID}
			current.ResellAmount = nil
			current.LastSaleDate = req.Date
			current.LastSaleAmount = &locked.Price
			locked.Status, locked.ResolvedAt, locked.Gift = "accepted", req.Date, current
			sourceSaved = saved
			saved.Owner = domain.Peer{Type: domain.PeerTypeUser, ID: locked.BuyerUserID}
			result.Offer = locked
			result.Unique = current
			result.Saved = saved
			send.Media.ServiceAction.StarGiftUnique = transferUniqueAction(current, req.OwnerUserID, saved.Owner, saved)
			send.Media.ServiceAction.StarGiftUnique.FromOffer = true
			resaleAmount := locked.Price
			send.Media.ServiceAction.StarGiftUnique.ResaleAmount = &resaleAmount
			return nil
		},
		after: func(ctx context.Context, tx pgx.Tx, sent domain.SendPrivateTextResult) error {
			if req.Decline {
				return nil
			}
			msgID := sent.RecipientMessage.ID
			if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts SET owner_peer_type='user',owner_peer_id=$2,from_user_id=$3,
			 msg_id=$4,saved_id=0,upgrade_msg_id=$4,gift_date=$5,name_hidden=false,unsaved=false,pinned_order=0,can_transfer_at=0
			 WHERE id=$1`, result.Saved.ID, result.Offer.BuyerUserID, req.OwnerUserID, msgID, req.Date); err != nil {
				return err
			}
			if err := registerUserStarGiftMessageRef(ctx, tx, result.Offer.BuyerUserID, msgID,
				result.Saved.ID, result.Unique.ID); err != nil {
				return err
			}
			result.Saved.Owner = domain.Peer{Type: domain.PeerTypeUser, ID: result.Offer.BuyerUserID}
			result.Saved.FromUserID, result.Saved.MsgID, result.Saved.SavedID, result.Saved.UpgradeMsgID, result.Saved.Date = req.OwnerUserID, msgID, 0, msgID, req.Date
			if _, err := tx.Exec(ctx, `INSERT INTO star_gift_sales(unique_gift_id,seller_peer_type,seller_peer_id,
			 buyer_peer_type,buyer_peer_id,currency,amount,commission_amount,sold_at,command_key)
			 VALUES($1,'user',$2,'user',$3,$4,$5,$6,$7,$8)`, result.Offer.UniqueGiftID, req.OwnerUserID,
				result.Offer.BuyerUserID, string(result.Offer.Price.Currency), result.Offer.Price.Amount, commissionAmount,
				req.Date, fmt.Sprintf("offer:%d", result.Offer.ID)); err != nil {
				return err
			}
			if _, err := s.retireUserStarGiftMessagesTx(ctx, tx, sourceSaved, result.Unique, req.Date); err != nil {
				return err
			}
			return updateStarGiftResaleProjection(ctx, tx, result.Offer.Gift.GiftID)
		},
	}
	sent, err := s.messages.sendPrivateTextWithHooks(ctx, messageReq, hooks)
	if err != nil {
		return domain.StarGiftOfferResult{}, err
	}
	if sent.Duplicate {
		reloaded, loadErr := s.loadOfferByBuyerRandom(ctx, offer.BuyerUserID, offer.RandomID, sent)
		if loadErr != nil {
			return domain.StarGiftOfferResult{}, loadErr
		}
		reloaded.Duplicate = true
		return reloaded, nil
	}
	result.Send = sent
	return result, nil
}

func (s *StarGiftLifecycleStore) expireStarGiftOffers(ctx context.Context, now int) error {
	if now <= 0 || s.messages == nil {
		return nil
	}
	if _, err := s.expireStarGiftOffersBatch(ctx, now, 100); err != nil {
		return err
	}
	_, err := s.dispatchStarGiftOfferResolutions(ctx, 100)
	return err
}

func (s *StarGiftLifecycleStore) expireStarGiftOffersBatch(ctx context.Context, now, limit int) (int, error) {
	if now <= 0 || limit <= 0 {
		return 0, nil
	}
	processed := 0
	err := withTx(ctx, s.db, "expire star gift offers", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id,buyer_user_id,owner_peer_type,owner_peer_id,unique_gift_id,currency,amount,onchain
FROM star_gift_offers WHERE status='pending' AND expires_at<=$1 ORDER BY expires_at,id LIMIT $2 FOR UPDATE SKIP LOCKED`, now, limit)
		if err != nil {
			return err
		}
		type expired struct {
			id, buyer, ownerID, uniqueID, amount int64
			ownerType, currency                  string
			onchain                              bool
		}
		items := make([]expired, 0)
		for rows.Next() {
			var item expired
			if err := rows.Scan(&item.id, &item.buyer, &item.ownerType, &item.ownerID, &item.uniqueID, &item.currency, &item.amount, &item.onchain); err != nil {
				rows.Close()
				return err
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, item := range items {
			// An on-chain offer moves its value on the chain; expiry only closes
			// the row and must never credit an internal balance.
			if !item.onchain {
				owner := domain.Peer{Type: domain.PeerType(item.ownerType), ID: item.ownerID}
				if err := s.creditLifecycleAmount(ctx, tx, item.buyer,
					domain.StarGiftAmount{Currency: domain.StarGiftCurrency(item.currency), Amount: item.amount},
					domain.StarsReasonGiftOffer, owner, now, "Expired gift offer refund"); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE star_gift_offers SET status='expired',resolved_at=$2 WHERE id=$1`, item.id, now); err != nil {
				return err
			}
		}
		processed = len(items)
		return nil
	})
	return processed, err
}

func (s *StarGiftLifecycleStore) dispatchStarGiftOfferResolutions(ctx context.Context, limit int) (int, error) {
	if limit <= 0 || s.messages == nil {
		return 0, nil
	}
	rows, err := s.db.Query(ctx, `SELECT id,buyer_user_id,owner_peer_id,unique_gift_id,currency,amount,resolved_at,status
FROM star_gift_offers WHERE status IN ('expired','cancelled') AND NOT resolution_notified ORDER BY id LIMIT $1`, limit)
	if err != nil {
		return 0, err
	}
	type notice struct {
		id, buyer, owner, uniqueID, amount int64
		currency, status                   string
		date                               int
	}
	items := make([]notice, 0)
	for rows.Next() {
		var item notice
		if err := rows.Scan(&item.id, &item.buyer, &item.owner, &item.uniqueID, &item.currency, &item.amount, &item.date, &item.status); err != nil {
			rows.Close()
			return 0, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, item := range items {
		gift, found, err := NewStarGiftStore(s.db).UniqueByID(ctx, item.uniqueID)
		if err != nil || !found {
			return 0, domain.ErrStarGiftOfferInvalid
		}
		_, err = s.messages.SendPrivateText(ctx, domain.SendPrivateTextRequest{SenderUserID: item.owner, RecipientUserID: item.buyer,
			RandomID: lifecycleCommandRandomID("resolve-offer-outbox", item.id, item.status), Date: item.date,
			Media: &domain.MessageMedia{Kind: domain.MessageMediaKindService, ServiceAction: &domain.MessageServiceAction{
				Kind: domain.MessageServiceActionStarGiftOfferDeclined, StarGiftOfferDeclined: &domain.MessageStarGiftOfferDeclinedAction{
					Gift: gift, Price: domain.StarGiftAmount{Currency: domain.StarGiftCurrency(item.currency), Amount: item.amount}, Expired: item.status == "expired"}}}})
		if err != nil {
			return 0, err
		}
		if _, err := s.db.Exec(ctx, `UPDATE star_gift_offers SET resolution_notified=true WHERE id=$1 AND status=$2`, item.id, item.status); err != nil {
			return 0, err
		}
	}
	return len(items), nil
}

func (s *StarGiftLifecycleStore) refundPendingStarGiftOffersExcept(ctx context.Context, tx pgx.Tx, uniqueID, exceptID int64, date int) error {
	rows, err := tx.Query(ctx, `SELECT id,buyer_user_id,currency,amount,owner_peer_type,owner_peer_id,onchain
	 FROM star_gift_offers WHERE unique_gift_id=$1 AND status='pending' AND id<>$2 FOR UPDATE`, uniqueID, exceptID)
	if err != nil {
		return err
	}
	type item struct {
		id, buyer, amount, ownerID int64
		currency, ownerType        string
		onchain                    bool
	}
	items := make([]item, 0)
	for rows.Next() {
		var v item
		if err := rows.Scan(&v.id, &v.buyer, &v.currency, &v.amount, &v.ownerType, &v.ownerID, &v.onchain); err != nil {
			rows.Close()
			return err
		}
		items = append(items, v)
	}
	rows.Close()
	for _, v := range items {
		if !v.onchain {
			if err := s.creditLifecycleAmount(ctx, tx, v.buyer, domain.StarGiftAmount{Currency: domain.StarGiftCurrency(v.currency), Amount: v.amount},
				domain.StarsReasonGiftOffer, domain.Peer{Type: domain.PeerType(v.ownerType), ID: v.ownerID}, date, "Gift offer refund"); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE star_gift_offers SET status='cancelled',resolved_at=$2 WHERE id=$1`, v.id, date); err != nil {
			return err
		}
	}
	return nil
}

func (s *StarGiftLifecycleStore) transferStarGiftWithoutPrivateMessage(ctx context.Context, req domain.StarGiftTransferRequest) (domain.StarGiftTransferResult, error) {
	var result domain.StarGiftTransferResult
	err := withTx(ctx, s.db, "transfer star gift to channel", func(tx pgx.Tx) error {
		saved, unique, err := lockTransferableStarGift(ctx, tx, req.ActorUserID, req.Ref, req.Date)
		if err != nil {
			return err
		}
		if saved.TransferStars != req.ChargeStars {
			return domain.ErrStarGiftTransferUnavailable
		}
		if err := ensureNoStarGiftMarketConflict(ctx, tx, unique.ID); err != nil {
			return err
		}
		balance, err := s.debitLifecycleAmount(ctx, tx, req.ActorUserID,
			domain.StarGiftAmount{Currency: domain.StarGiftCurrencyStars, Amount: req.ChargeStars},
			domain.StarsReasonGiftTransfer, req.To, req.Date, "Star gift transfer")
		if err != nil {
			return err
		}
		if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
			return err
		}
		sourceSaved := saved
		if _, err := tx.Exec(ctx, `UPDATE unique_star_gifts SET owner_peer_type='channel',owner_peer_id=$2,updated_at=now() WHERE id=$1`, unique.ID, req.To.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts SET owner_peer_type='channel',owner_peer_id=$2,from_user_id=$3,
		 msg_id=0,saved_id=id,upgrade_msg_id=0,gift_date=$4,name_hidden=false,unsaved=false,pinned_order=0,can_transfer_at=0 WHERE id=$1`,
			saved.ID, req.To.ID, req.ActorUserID, req.Date); err != nil {
			return err
		}
		unique.Owner = req.To
		saved.Owner, saved.MsgID, saved.SavedID, saved.UpgradeMsgID, saved.Date = req.To, 0, saved.ID, 0, req.Date
		saved.FromUserID = req.ActorUserID
		action := domain.ChannelMessageAction{Type: domain.ChannelActionStarGiftUnique,
			StarGiftUnique: transferUniqueAction(unique, req.ActorUserID, req.To, saved)}
		if err := NewChannelStore(tx).appendStarGiftAdminLogTx(ctx, tx, req.To.ID, req.ActorUserID, saved.ID, req.Date, action); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO star_gift_transfer_commands(actor_user_id,command_key,unique_gift_id,
		 from_peer_type,from_peer_id,to_peer_type,to_peer_id,charge_stars,balance_after,created_at)
		 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, req.ActorUserID, strings.TrimSpace(req.CommandKey), unique.ID,
			string(req.Ref.Owner.Type), req.Ref.Owner.ID, string(req.To.Type), req.To.ID, req.ChargeStars, balance.Balance, req.Date); err != nil {
			return err
		}
		result.Saved, result.Unique, result.Balance = saved, unique, balance
		if sourceSaved.Owner.Type == domain.PeerTypeUser {
			if _, err := s.retireUserStarGiftMessagesTx(ctx, tx, sourceSaved, unique, req.Date); err != nil {
				return err
			}
		}
		return nil
	})
	return result, err
}

func lockTransferableStarGift(ctx context.Context, tx pgx.Tx, actorUserID int64, ref domain.SavedStarGiftRef, now int) (domain.SavedStarGift, domain.UniqueStarGift, error) {
	saved, unique, err := lockOwnedUniqueStarGift(ctx, tx, actorUserID, ref)
	if err != nil || saved.CanTransferAt > now {
		return domain.SavedStarGift{}, domain.UniqueStarGift{}, domain.ErrStarGiftTransferUnavailable
	}
	return saved, unique, nil
}

// lockOwnedUniqueStarGift locks the live ownership aggregate without applying a
// transfer cooldown. Independent capabilities such as dropping original details
// must not be accidentally blocked by can_transfer_at.
func lockOwnedUniqueStarGift(ctx context.Context, tx pgx.Tx, actorUserID int64, ref domain.SavedStarGiftRef) (domain.SavedStarGift, domain.UniqueStarGift, error) {
	saved, err := lockSavedStarGiftForUpgrade(ctx, tx, ref)
	if err != nil {
		return domain.SavedStarGift{}, domain.UniqueStarGift{}, err
	}
	if !saved.LifecycleStatus.Live() || saved.UniqueGiftID == 0 || saved.Owner != ref.Owner ||
		saved.Owner.Type == domain.PeerTypeUser && saved.Owner.ID != actorUserID {
		return domain.SavedStarGift{}, domain.UniqueStarGift{}, domain.ErrStarGiftTransferUnavailable
	}
	unique, found, err := NewStarGiftStore(tx).UniqueByID(ctx, saved.UniqueGiftID)
	if err != nil {
		return domain.SavedStarGift{}, domain.UniqueStarGift{}, err
	}
	if !found || unique.Burned || unique.OwnerAddress != "" || unique.Owner != saved.Owner {
		return domain.SavedStarGift{}, domain.UniqueStarGift{}, domain.ErrStarGiftTransferUnavailable
	}
	return saved, unique, nil
}

func ensureNoStarGiftMarketConflict(ctx context.Context, tx pgx.Tx, uniqueID int64) error {
	var listing, offers bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM star_gift_listings WHERE unique_gift_id=$1),
	 EXISTS(SELECT 1 FROM star_gift_offers WHERE unique_gift_id=$1 AND status='pending')`, uniqueID).Scan(&listing, &offers); err != nil {
		return err
	}
	if listing || offers {
		return domain.ErrStarGiftTransferUnavailable
	}
	return nil
}

func transferUniqueAction(unique domain.UniqueStarGift, fromUserID int64, to domain.Peer, saved domain.SavedStarGift) *domain.MessageStarGiftUniqueAction {
	peer := to
	savedID := saved.SavedID
	canCraftAt := saved.CanCraftAt
	if to.Type == domain.PeerTypeUser {
		// peer and saved_id are a shared channel-only TL flag. A user-owned
		// transferred gift is managed by this action message's id.
		peer = domain.Peer{}
		savedID = 0
	} else {
		// Preserve the durable entitlement for a future transfer back to a user,
		// but keep channel Craft hidden until its write/update path exists.
		canCraftAt = 0
	}
	return &domain.MessageStarGiftUniqueAction{Gift: unique, FromUserID: fromUserID, Peer: peer,
		SavedID: savedID, Transferred: true, Saved: true, CanExportAt: saved.CanExportAt,
		TransferStars: saved.TransferStars, CanTransferAt: saved.CanTransferAt, CanResellAt: saved.CanResellAt,
		DropOriginalDetailsStars: saved.DropOriginalDetailsStars, CanCraftAt: canCraftAt}
}

func (s *StarGiftLifecycleStore) debitLifecycleAmount(ctx context.Context, tx pgx.Tx, userID int64, amount domain.StarGiftAmount,
	reason domain.StarsTransactionReason, peer domain.Peer, date int, title string) (domain.StarsBalance, error) {
	if amount.Amount == 0 {
		var balance domain.StarsBalance
		balance.UserID = userID
		err := tx.QueryRow(ctx, `SELECT balance,granted FROM stars_balances WHERE user_id=$1`, userID).Scan(&balance.Balance, &balance.Granted)
		if errors.Is(err, pgx.ErrNoRows) {
			return balance, nil
		}
		return balance, err
	}
	if amount.Currency == domain.StarGiftCurrencyTON {
		if _, err := s.ensureTonGrantTx(ctx, tx, userID, date); err != nil {
			return domain.StarsBalance{}, err
		}
		var balance int64
		if err := tx.QueryRow(ctx, `UPDATE ton_balances SET balance_nanoton=balance_nanoton-$2,updated_at=now()
		 WHERE user_id=$1 AND balance_nanoton>=$2 RETURNING balance_nanoton`, userID, amount.Amount).Scan(&balance); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.StarsBalance{}, domain.ErrStarsInsufficient
			}
			return domain.StarsBalance{}, err
		}
		_, err := tx.Exec(ctx, `INSERT INTO ton_transactions(user_id,amount_nanoton,reason,peer_type,peer_id,date)
		 VALUES($1,$2,$3,$4,$5,$6)`, userID, -amount.Amount, string(reason), nullableStarGiftPeerType(peer), nullableStarGiftPeerID(peer), date)
		return domain.StarsBalance{UserID: userID, Balance: balance}, err
	}
	result := domain.StarsBalance{UserID: userID}
	var current int64
	if err := tx.QueryRow(ctx, `SELECT balance,granted FROM stars_balances WHERE user_id=$1 FOR UPDATE`, userID).Scan(&current, &result.Granted); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.StarsBalance{}, domain.ErrStarsInsufficient
		}
		return domain.StarsBalance{}, err
	}
	if current < amount.Amount {
		return domain.StarsBalance{}, domain.ErrStarsInsufficient
	}
	if err := tx.QueryRow(ctx, `UPDATE stars_balances SET balance=balance-$2,updated_at=now() WHERE user_id=$1 RETURNING balance`, userID, amount.Amount).Scan(&result.Balance); err != nil {
		return domain.StarsBalance{}, err
	}
	if err := insertStarsTxn(ctx, tx, userID, -amount.Amount, reason, peer, date, title, ""); err != nil {
		return domain.StarsBalance{}, err
	}
	return result, nil
}

func (s *StarGiftLifecycleStore) creditLifecycleAmount(ctx context.Context, tx pgx.Tx, userID int64, amount domain.StarGiftAmount,
	reason domain.StarsTransactionReason, peer domain.Peer, date int, title string) error {
	if amount.Currency == domain.StarGiftCurrencyTON {
		if _, err := tx.Exec(ctx, `INSERT INTO ton_balances(user_id,balance_nanoton,granted) VALUES($1,$2,false)
		 ON CONFLICT(user_id) DO UPDATE SET balance_nanoton=ton_balances.balance_nanoton+EXCLUDED.balance_nanoton,updated_at=now()`, userID, amount.Amount); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO ton_transactions(user_id,amount_nanoton,reason,peer_type,peer_id,date)
		 VALUES($1,$2,$3,$4,$5,$6)`, userID, amount.Amount, string(reason), nullableStarGiftPeerType(peer), nullableStarGiftPeerID(peer), date)
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO stars_balances(user_id,balance,updated_at) VALUES($1,$2,now())
	 ON CONFLICT(user_id) DO UPDATE SET balance=stars_balances.balance+EXCLUDED.balance,updated_at=now()`, userID, amount.Amount); err != nil {
		return err
	}
	return insertStarsTxn(ctx, tx, userID, amount.Amount, reason, peer, date, title, "")
}

// creditPeerLifecycleAmount credits marketplace proceeds to the actual gift
// owner. Channel Stars and TON are isolated local revenue ledgers; neither is
// redirected to the administrator who happened to execute the RPC.
func (s *StarGiftLifecycleStore) creditPeerLifecycleAmount(ctx context.Context, tx pgx.Tx, owner domain.Peer,
	actorUserID int64, amount domain.StarGiftAmount, reason domain.StarsTransactionReason, counterparty domain.Peer,
	giftID int64, date int, title string) (int64, int64, error) {
	if !validLifecyclePeer(owner) || actorUserID <= 0 || !amount.Valid() || giftID <= 0 || date <= 0 {
		return 0, 0, domain.ErrStarGiftResaleUnavailable
	}
	permille := s.market.StarsProceedsPermille
	if amount.Currency == domain.StarGiftCurrencyTON {
		permille = s.market.TONProceedsPermille
	}
	proceeds := amount.Amount/1000*int64(permille) + amount.Amount%1000*int64(permille)/1000
	commission := amount.Amount - proceeds
	credited := amount
	credited.Amount = proceeds
	if owner.Type == domain.PeerTypeUser {
		if proceeds > 0 {
			if err := s.creditLifecycleAmount(ctx, tx, owner.ID, credited, reason, counterparty, date, title); err != nil {
				return 0, 0, err
			}
		}
		var balance int64
		if amount.Currency == domain.StarGiftCurrencyTON {
			if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance_nanoton FROM ton_balances WHERE user_id=$1),0)`, owner.ID).Scan(&balance); err != nil {
				return 0, 0, err
			}
		} else if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance FROM stars_balances WHERE user_id=$1),0)`, owner.ID).Scan(&balance); err != nil {
			return 0, 0, err
		}
		return balance, commission, nil
	}

	var balance int64
	if amount.Currency == domain.StarGiftCurrencyTON {
		if proceeds == 0 {
			err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance_nanoton FROM channel_ton_balances WHERE channel_id=$1),0)`, owner.ID).Scan(&balance)
			return balance, commission, err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO channel_ton_balances(channel_id,balance_nanoton) VALUES($1,$2)
			ON CONFLICT(channel_id) DO UPDATE SET balance_nanoton=channel_ton_balances.balance_nanoton+EXCLUDED.balance_nanoton,updated_at=now()
			RETURNING balance_nanoton`, owner.ID, proceeds).Scan(&balance); err != nil {
			return 0, 0, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO channel_ton_transactions
			(channel_id,actor_user_id,amount_nanoton,reason,peer_type,peer_id,gift_id,date)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, owner.ID, actorUserID, proceeds, string(reason),
			string(counterparty.Type), counterparty.ID, giftID, date); err != nil {
			return 0, 0, err
		}
		return balance, commission, nil
	}
	if proceeds == 0 {
		err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance FROM channel_stars_balances WHERE channel_id=$1),0)`, owner.ID).Scan(&balance)
		return balance, commission, err
	}
	if err := tx.QueryRow(ctx, `INSERT INTO channel_stars_balances(channel_id,balance) VALUES($1,$2)
		ON CONFLICT(channel_id) DO UPDATE SET balance=channel_stars_balances.balance+EXCLUDED.balance,updated_at=now()
		RETURNING balance`, owner.ID, proceeds).Scan(&balance); err != nil {
		return 0, 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO channel_stars_transactions
		(channel_id,actor_user_id,amount,reason,peer_type,peer_id,gift_id,date)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, owner.ID, actorUserID, proceeds, string(reason),
		string(counterparty.Type), counterparty.ID, giftID, date); err != nil {
		return 0, 0, err
	}
	return balance, commission, nil
}

func (s *StarGiftLifecycleStore) loadTransferReplay(ctx context.Context, req domain.StarGiftTransferRequest, sent domain.SendPrivateTextResult) (domain.StarGiftTransferResult, error) {
	var uniqueID, balance int64
	if err := s.db.QueryRow(ctx, `SELECT unique_gift_id,balance_after FROM star_gift_transfer_commands WHERE actor_user_id=$1 AND command_key=$2`,
		req.ActorUserID, strings.TrimSpace(req.CommandKey)).Scan(&uniqueID, &balance); err != nil {
		return domain.StarGiftTransferResult{}, err
	}
	unique, found, err := NewStarGiftStore(s.db).UniqueByID(ctx, uniqueID)
	if err != nil || !found {
		return domain.StarGiftTransferResult{}, domain.ErrStarGiftTransferUnavailable
	}
	saved, found, err := savedStarGiftByUniqueID(ctx, s.db, uniqueID)
	if err != nil || !found {
		return domain.StarGiftTransferResult{}, domain.ErrStarGiftTransferUnavailable
	}
	uniqueCopy := unique
	saved.Unique = &uniqueCopy
	return domain.StarGiftTransferResult{Saved: saved, Unique: unique, Balance: domain.StarsBalance{UserID: req.ActorUserID, Balance: balance}, Send: sent, Duplicate: true}, nil
}

func savedStarGiftByUniqueID(ctx context.Context, db sqlcgen.DBTX, uniqueID int64) (domain.SavedStarGift, bool, error) {
	row := db.QueryRow(ctx, `SELECT p.id,p.owner_peer_type,p.owner_peer_id,p.from_user_id,p.gift_id,p.catalog_revision_id,
	 p.msg_id,p.saved_id,p.gift_date,p.name_hidden,p.unsaved,p.converted,p.convert_stars,p.prepaid_upgrade_stars,p.prepaid_upgrade_hash,p.gift_num,p.paid_stars,
	 p.lifecycle_status,p.transfer_stars,p.can_export_at,p.can_transfer_at,p.can_resell_at,p.drop_original_details_stars,p.can_craft_at,
	 p.message,p.message_entities::text,COALESCE(p.unique_gift_id,0),p.upgrade_msg_id,p.pinned_order,
	 COALESCE((SELECT array_agg(i.collection_id ORDER BY c.sort_order,i.collection_id) FROM star_gift_collection_items i
	 JOIN star_gift_collections c ON c.collection_id=i.collection_id WHERE i.saved_gift_id=p.id),ARRAY[]::integer[])
	 FROM peer_star_gifts p WHERE p.unique_gift_id=$1`, uniqueID)
	saved, err := scanSavedStarGift(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SavedStarGift{}, false, nil
	}
	return saved, err == nil, err
}

func updateStarGiftResaleProjection(ctx context.Context, db sqlcgen.DBTX, giftID int64) error {
	_, err := db.Exec(ctx, `UPDATE star_gift_catalog c SET
 availability_resale=(SELECT COUNT(*) FROM star_gift_listings l JOIN unique_star_gifts u ON u.id=l.unique_gift_id WHERE u.gift_id=c.gift_id AND NOT l.suspended),
 resell_min_stars=COALESCE((SELECT MIN(l.amount) FROM star_gift_listings l JOIN unique_star_gifts u ON u.id=l.unique_gift_id WHERE u.gift_id=c.gift_id AND l.currency='XTR' AND NOT l.suspended
   AND l.amount <= $2 * (SELECT r.stars FROM star_gift_catalog_revisions r WHERE r.id=c.active_revision_id)),0),
 updated_at=now() WHERE c.gift_id=$1`, giftID, domain.StarGiftResaleFloorMultiple)
	return err
}

func (s *StarGiftLifecycleStore) SetStarGiftNotifications(ctx context.Context, userID, channelID int64, enabled bool) error {
	if userID <= 0 || channelID <= 0 {
		return domain.ErrStarGiftOwnerInvalid
	}
	_, err := s.db.Exec(ctx, `INSERT INTO star_gift_notification_settings(user_id,channel_id,enabled) VALUES($1,$2,$3)
ON CONFLICT(user_id,channel_id) DO UPDATE SET enabled=EXCLUDED.enabled,updated_at=now()`, userID, channelID, enabled)
	return err
}

func (s *StarGiftLifecycleStore) StarGiftNotificationsEnabled(ctx context.Context, userID, channelID int64) (bool, error) {
	if s == nil || s.db == nil || userID <= 0 || channelID <= 0 {
		return false, domain.ErrStarGiftOwnerInvalid
	}
	var enabled bool
	err := s.db.QueryRow(ctx, `SELECT COALESCE((
SELECT enabled FROM star_gift_notification_settings
WHERE user_id=$1 AND channel_id=$2
),TRUE)`, userID, channelID).Scan(&enabled)
	return enabled, err
}

func (s *StarGiftLifecycleStore) RecordStarGiftWithdrawal(ctx context.Context, req domain.StarGiftWithdrawalRequest, provider, providerRequestID, url string, expiresAt int) (domain.StarGiftWithdrawal, error) {
	if req.UserID <= 0 || !req.Ref.Valid() || req.Date <= 0 || expiresAt <= req.Date || strings.TrimSpace(provider) == "" || strings.TrimSpace(providerRequestID) == "" || strings.TrimSpace(url) == "" {
		return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
	}
	err := withTx(ctx, s.db, "record star gift withdrawal", func(tx pgx.Tx) error {
		saved, err := lockSavedStarGiftForUpgrade(ctx, tx, req.Ref)
		if err != nil {
			return err
		}
		if saved.Owner != (domain.Peer{Type: domain.PeerTypeUser, ID: req.UserID}) || !saved.LifecycleStatus.Live() || saved.UniqueGiftID == 0 || saved.CanExportAt > req.Date {
			return domain.ErrStarGiftTransferUnavailable
		}
		var existingID int64
		var existingStatus string
		var existingExpires int
		err = tx.QueryRow(ctx, `SELECT id,status,expires_at FROM star_gift_withdrawal_requests WHERE unique_gift_id=$1 FOR UPDATE`, saved.UniqueGiftID).
			Scan(&existingID, &existingStatus, &existingExpires)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			if existingStatus == "completed" || existingStatus == "pending" && existingExpires > req.Date {
				return nil
			}
			_, err = tx.Exec(ctx, `UPDATE star_gift_withdrawal_requests SET provider=$2,provider_request_id=$3,url=$4,
status='pending',created_at=$5,expires_at=$6,completed_at=0 WHERE id=$1`, existingID, provider, providerRequestID, url, req.Date, expiresAt)
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO star_gift_withdrawal_requests(unique_gift_id,owner_user_id,provider,provider_request_id,url,created_at,expires_at)
VALUES($1,$2,$3,$4,$5,$6,$7)`, saved.UniqueGiftID, req.UserID, provider, providerRequestID, url, req.Date, expiresAt)
		return err
	})
	if err != nil {
		return domain.StarGiftWithdrawal{}, err
	}
	// If an unexpired request already existed, return it instead of exposing a
	// newly generated but unpersisted bearer URL.
	saved, found, err := NewStarGiftStore(s.db).GetByRef(ctx, req.Ref)
	if err != nil || !found {
		return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
	}
	return s.resolveStarGiftWithdrawalByUniqueID(ctx, saved.UniqueGiftID)
}

// DeleteStarGift implements payments.deleteStarGift. Only a plain received
// gift that carries no Stars can be deleted. Refused with
// ErrStarGiftDeleteUnavailable:
//
//   - a gift upgraded into a collectible (NFT) — destroying a collectible is a
//     different operation with its own financial rules;
//   - a limited-edition or auction gift — the release is a scarce, numbered
//     object and the delete is irreversible;
//   - a gift with a conversion value or a prepaid upgrade — deleting it would
//     silently destroy Stars the owner or the sender can still claim.
//
// This mirrors TDLib's deleteGift preconditions (not unique, availability_total
// == 0, convert_star_count == 0). TDLib also requires "not refunded"; this tree
// has no refunded saved-gift state, because a gift purchase is refunded at the
// invoice layer before the gift is delivered, so there is nothing to check.
//
// The saved gift row stays (upgrade commands, offers and transfers reference
// it), so the delete is a lifecycle transition: the gift leaves the profile and
// is dropped from every collection. The collection refresh runs under the same
// owner advisory lock as every other terminal transition, so a subsequent
// payments.getStarGiftCollections never answers NotModified for a changed
// membership.
func (s *StarGiftLifecycleStore) DeleteStarGift(ctx context.Context, req domain.StarGiftDeleteRequest) (domain.StarGiftDeleteResult, error) {
	if s == nil || req.UserID <= 0 || !req.Ref.Valid() || req.Date <= 0 {
		return domain.StarGiftDeleteResult{}, domain.ErrStarGiftDeleteUnavailable
	}
	result := domain.StarGiftDeleteResult{}
	err := withTx(ctx, s.db, "delete star gift", func(tx pgx.Tx) error {
		// Consistent with convert/burn/transfer/export: take the owner's collection lock first, then
		// change the membership, otherwise removeSavedGiftFromCollections' recomputed hash and a
		// concurrent update would overwrite each other.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, starGiftCollectionLockKey(req.Ref.Owner)); err != nil {
			return fmt.Errorf("lock star gift owner collections: %w", err)
		}
		saved, err := lockSavedStarGiftForUpgrade(ctx, tx, req.Ref)
		if err != nil {
			return err
		}
		if saved.Owner != (domain.Peer{Type: domain.PeerTypeUser, ID: req.UserID}) {
			return domain.ErrStarGiftOwnerInvalid
		}
		if !saved.LifecycleStatus.Live() {
			return domain.ErrStarGiftDeleteUnavailable
		}
		allowed, err := starGiftDeletable(ctx, tx, saved)
		if err != nil {
			return err
		}
		if !allowed {
			return domain.ErrStarGiftDeleteUnavailable
		}
		result.SavedGiftID = saved.ID
		if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts
SET lifecycle_status=$2, unsaved=true, pinned_order=0 WHERE id=$1`, saved.ID, string(domain.StarGiftLifecycleDeleted)); err != nil {
			return err
		}
		if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
			return err
		}
		result.Deleted = true
		return nil
	})
	if err != nil {
		return domain.StarGiftDeleteResult{}, err
	}
	return result, nil
}

// starGiftDeletable applies the release-level rules of payments.deleteStarGift
// to a locked saved gift. The saved row already tells us whether the gift was
// upgraded, prepaid or carries a conversion value; the release revision adds
// the limited-edition and auction shapes.
func starGiftDeletable(ctx context.Context, tx pgx.Tx, saved domain.SavedStarGift) (bool, error) {
	if saved.UniqueGiftID != 0 || saved.ConvertStars > 0 || saved.PrepaidUpgradeStars > 0 || saved.PrepaidUpgradeHash != "" {
		return false, nil
	}
	var limited, auction bool
	if err := tx.QueryRow(ctx, `
SELECT limited, auction FROM star_gift_catalog_revisions WHERE id=$1`, saved.RevisionID).Scan(&limited, &auction); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("read star gift release: %w", err)
	}
	return !limited && !auction, nil
}

func (s *StarGiftLifecycleStore) ResolveStarGiftWithdrawal(ctx context.Context, providerRequestID string) (domain.StarGiftWithdrawal, bool, error) {
	providerRequestID = strings.TrimSpace(providerRequestID)
	if providerRequestID == "" || len(providerRequestID) > 256 {
		return domain.StarGiftWithdrawal{}, false, nil
	}
	var uniqueID int64
	if err := s.db.QueryRow(ctx, `SELECT unique_gift_id FROM star_gift_withdrawal_requests WHERE provider_request_id=$1`, providerRequestID).Scan(&uniqueID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.StarGiftWithdrawal{}, false, nil
		}
		return domain.StarGiftWithdrawal{}, false, err
	}
	withdrawal, err := s.resolveStarGiftWithdrawalByUniqueID(ctx, uniqueID)
	return withdrawal, err == nil, err
}

func (s *StarGiftLifecycleStore) resolveStarGiftWithdrawalByUniqueID(ctx context.Context, uniqueID int64) (domain.StarGiftWithdrawal, error) {
	var out domain.StarGiftWithdrawal
	if err := s.db.QueryRow(ctx, `SELECT provider_request_id,url,expires_at,status FROM star_gift_withdrawal_requests WHERE unique_gift_id=$1`, uniqueID).
		Scan(&out.ProviderRequestID, &out.URL, &out.ExpiresAt, &out.Status); err != nil {
		return domain.StarGiftWithdrawal{}, err
	}
	gift, found, err := NewStarGiftStore(s.db).UniqueByID(ctx, uniqueID)
	if err != nil || !found {
		return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
	}
	out.Gift = gift
	return out, nil
}

// CompleteStarGiftWithdrawal completes a legacy local export: the gift leaves
// the server ledger and is stamped with synthetic telesrv addresses.
func (s *StarGiftLifecycleStore) CompleteStarGiftWithdrawal(ctx context.Context, providerRequestID string, date int) (domain.StarGiftWithdrawal, error) {
	return s.completeStarGiftWithdrawal(ctx, providerRequestID, "", "", date)
}

// CompleteStarGiftWithdrawalOnChain completes a real TON export. The owner and
// gift addresses were independently verified on mainnet by the caller
// (CustomFragment) before this is reached, so they are written verbatim; no
// synthetic address is manufactured.
func (s *StarGiftLifecycleStore) CompleteStarGiftWithdrawalOnChain(ctx context.Context, providerRequestID, ownerAddress, giftAddress string, date int) (domain.StarGiftWithdrawal, error) {
	ownerAddress = strings.TrimSpace(ownerAddress)
	giftAddress = strings.TrimSpace(giftAddress)
	if ownerAddress == "" || giftAddress == "" || len(ownerAddress) > 256 || len(giftAddress) > 256 {
		return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
	}
	// Store the friendly address form, matching wallet links, so a later
	// comparison between the two never fails on a 0:hex vs base64 spelling.
	ownerCanonical, err := ton.ParseAddress(ownerAddress)
	if err != nil {
		return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
	}
	giftCanonical, err := ton.ParseAddress(giftAddress)
	if err != nil {
		return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
	}
	return s.completeStarGiftWithdrawal(ctx, providerRequestID, ownerCanonical.String(), giftCanonical.String(), date)
}

// completeStarGiftWithdrawal is the shared body of the local and on-chain
// completions. Empty addresses mean the legacy local export, whose synthetic
// addresses are derived from the provider request id and the gift slug.
func (s *StarGiftLifecycleStore) completeStarGiftWithdrawal(ctx context.Context, providerRequestID, ownerAddress, giftAddress string, date int) (domain.StarGiftWithdrawal, error) {
	providerRequestID = strings.TrimSpace(providerRequestID)
	if providerRequestID == "" || len(providerRequestID) > 256 || date <= 0 {
		return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
	}
	expired := false
	err := withTx(ctx, s.db, "complete star gift withdrawal", func(tx pgx.Tx) error {
		var uniqueID, ownerUserID int64
		var status string
		var expiresAt int
		if err := tx.QueryRow(ctx, `SELECT unique_gift_id,owner_user_id,status,expires_at FROM star_gift_withdrawal_requests
WHERE provider_request_id=$1 FOR UPDATE`, providerRequestID).Scan(&uniqueID, &ownerUserID, &status, &expiresAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return domain.ErrStarGiftWithdrawalUnavailable
			}
			return err
		}
		if status == "completed" {
			return nil
		}
		if status != "pending" || expiresAt <= date {
			expired = true
			_, err := tx.Exec(ctx, `UPDATE star_gift_withdrawal_requests SET status='failed',completed_at=$2 WHERE provider_request_id=$1`, providerRequestID, date)
			return err
		}
		saved, found, err := lockSavedStarGiftByUniqueID(ctx, tx, uniqueID)
		if err != nil || !found || saved.Owner != (domain.Peer{Type: domain.PeerTypeUser, ID: ownerUserID}) || !saved.LifecycleStatus.Live() {
			return domain.ErrStarGiftWithdrawalUnavailable
		}
		unique, found, err := NewStarGiftStore(tx).UniqueByID(ctx, uniqueID)
		if err != nil || !found || unique.Owner != saved.Owner || unique.Burned || unique.OwnerAddress != "" {
			return domain.ErrStarGiftWithdrawalUnavailable
		}
		if err := s.refundPendingStarGiftOffers(ctx, tx, uniqueID, date, "gift exported"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM star_gift_listings WHERE unique_gift_id=$1`, uniqueID); err != nil {
			return err
		}
		if err := removeSavedGiftFromCollections(ctx, tx, saved.Owner, saved.ID); err != nil {
			return err
		}
		resolvedOwner := ownerAddress
		if resolvedOwner == "" {
			resolvedOwner = "telesrv-owner:" + providerRequestID
		}
		resolvedGift := giftAddress
		if resolvedGift == "" {
			requestHash := sha256.Sum256([]byte(providerRequestID))
			resolvedGift = fmt.Sprintf("telesrv-gift:%s:%x", unique.Slug, requestHash[:8])
		}
		if _, err := tx.Exec(ctx, `UPDATE unique_star_gifts SET owner_peer_type=NULL,owner_peer_id=NULL,
owner_address=$2,gift_address=$3,craft_chance_permille=0,updated_at=now() WHERE id=$1`, uniqueID, resolvedOwner, resolvedGift); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE peer_star_gifts SET lifecycle_status='exported',unsaved=true,pinned_order=0,can_craft_at=0 WHERE id=$1`, saved.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE star_gift_withdrawal_requests SET status='completed',completed_at=$2 WHERE provider_request_id=$1`, providerRequestID, date); err != nil {
			return err
		}
		unique.Owner = domain.Peer{}
		unique.OwnerAddress = resolvedOwner
		unique.GiftAddress = resolvedGift
		unique.CraftChancePermille = 0
		if _, err := s.retireUserStarGiftMessagesTx(ctx, tx, saved, unique, date); err != nil {
			return err
		}
		return updateStarGiftResaleProjection(ctx, tx, unique.GiftID)
	})
	if err != nil {
		return domain.StarGiftWithdrawal{}, err
	}
	if expired {
		return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
	}
	withdrawal, found, err := s.ResolveStarGiftWithdrawal(ctx, providerRequestID)
	if err != nil || !found {
		return domain.StarGiftWithdrawal{}, domain.ErrStarGiftWithdrawalUnavailable
	}
	return withdrawal, nil
}

func (s *StarGiftLifecycleStore) TonBalance(ctx context.Context, userID int64) (int64, error) {
	if userID <= 0 {
		return 0, domain.ErrStarGiftOwnerInvalid
	}
	var balance int64
	err := withTx(ctx, s.db, "ensure internal ton grant", func(tx pgx.Tx) error {
		var err error
		balance, err = s.ensureTonGrantTx(ctx, tx, userID, int(time.Now().Unix()))
		return err
	})
	return balance, err
}

func (s *StarGiftLifecycleStore) ensureTonGrantTx(ctx context.Context, tx pgx.Tx, userID int64, date int) (int64, error) {
	// Claim before touching ton_balances, mirroring the Stars path. Only a
	// positive grant consumes the claim, so a disabled grant claims nothing.
	allowed := true
	if s.tonStartingGrant > 0 {
		var err error
		allowed, err = startingGrantAllowedTx(ctx, tx, startinggrant.KindTON, userID, s.startingGrantLock)
		if err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO ton_balances(user_id,balance_nanoton,granted) VALUES($1,0,false)
ON CONFLICT(user_id) DO NOTHING`, userID); err != nil {
		return 0, err
	}
	var balance int64
	var granted bool
	if err := tx.QueryRow(ctx, `SELECT balance_nanoton,granted FROM ton_balances WHERE user_id=$1 FOR UPDATE`, userID).
		Scan(&balance, &granted); err != nil {
		return 0, err
	}
	if granted {
		return balance, nil
	}
	// One-time per signup IP: a second account from the same address is marked
	// granted without credit.
	credited := int64(0)
	if allowed {
		credited = s.tonStartingGrant
	}
	if err := tx.QueryRow(ctx, `UPDATE ton_balances SET balance_nanoton=balance_nanoton+$2,granted=true,updated_at=now()
WHERE user_id=$1 RETURNING balance_nanoton`, userID, credited).Scan(&balance); err != nil {
		return 0, err
	}
	if allowed && s.tonStartingGrant > 0 {
		if _, err := tx.Exec(ctx, `INSERT INTO ton_transactions(user_id,amount_nanoton,reason,date)
VALUES($1,$2,$3,$4)`, userID, s.tonStartingGrant, string(domain.StarsReasonGrant), date); err != nil {
			return 0, err
		}
	}
	return balance, nil
}

// CreditWalletTon credits a user's internal TON wallet balance from a settled
// external top-up (e.g. an on-ramp gateway). commandKey makes it idempotent: the
// same key is credited at most once, so a reconciler retry after a lost settled
// mark cannot double-credit. The caller passes a stable key (the payment intent
// token).
func (s *StarGiftLifecycleStore) CreditWalletTon(ctx context.Context, userID, amountNanoton int64, commandKey string, date int) (int64, error) {
	if s == nil || s.db == nil || userID <= 0 || amountNanoton <= 0 || strings.TrimSpace(commandKey) == "" || date <= 0 {
		return 0, domain.ErrStarsInvalidAmount
	}
	var balance int64
	err := withTx(ctx, s.db, "credit wallet ton", func(tx pgx.Tx) error {
		// The buyer must still be an active account, like every other ledger
		// write; a deleted account is not credited.
		var active bool
		if err := tx.QueryRow(ctx, `SELECT deleted_at IS NULL FROM users WHERE id=$1 FOR SHARE`, userID).Scan(&active); err != nil {
			return err
		}
		if !active {
			return domain.ErrStarsInvalidAmount
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ton_balances(user_id,balance_nanoton,granted) VALUES($1,0,false)
ON CONFLICT(user_id) DO NOTHING`, userID); err != nil {
			return err
		}
		// Dedupe on (user, reason, command_key): a retry with the same key is a
		// no-op that reports the current balance.
		tag, err := tx.Exec(ctx, `INSERT INTO ton_transactions(user_id,amount_nanoton,reason,command_key,date)
VALUES($1,$2,$3,$4,$5)
ON CONFLICT (user_id, reason, command_key) WHERE command_key <> '' DO NOTHING`,
			userID, amountNanoton, string(domain.StarsReasonTopup), commandKey, date)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return tx.QueryRow(ctx, `SELECT balance_nanoton FROM ton_balances WHERE user_id=$1`, userID).Scan(&balance)
		}
		if err := tx.QueryRow(ctx, `UPDATE ton_balances SET balance_nanoton=balance_nanoton+$2,updated_at=now()
WHERE user_id=$1 RETURNING balance_nanoton`, userID, amountNanoton).Scan(&balance); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return balance, nil
}

func (s *StarGiftLifecycleStore) TonTransactions(ctx context.Context, userID int64, query domain.StarsTransactionQuery) (domain.TonTransactionPage, error) {
	if userID <= 0 {
		return domain.TonTransactionPage{}, domain.ErrStarGiftOwnerInvalid
	}
	query, err := domain.NormalizeStarsTransactionQuery(query)
	if err != nil {
		return domain.TonTransactionPage{}, err
	}
	if _, err := s.TonBalance(ctx, userID); err != nil {
		return domain.TonTransactionPage{}, err
	}
	where, order, args := starsTransactionQueryParts("user_id", "amount_nanoton", userID, query)
	rows, err := s.db.Query(ctx, `SELECT id,user_id,COALESCE(peer_type,''),COALESCE(peer_id,0),COALESCE(gift_id,0),
amount_nanoton,date,reason,comment FROM ton_transactions WHERE `+where+` ORDER BY id `+order+` LIMIT $2`, args...)
	if err != nil {
		return domain.TonTransactionPage{}, err
	}
	defer rows.Close()
	items := make([]domain.TonTransaction, 0, query.Limit+1)
	for rows.Next() {
		var item domain.TonTransaction
		var peerType string
		if err := rows.Scan(&item.ID, &item.UserID, &peerType, &item.Peer.ID, &item.GiftID, &item.Amount, &item.Date, &item.Reason, &item.Comment); err != nil {
			return domain.TonTransactionPage{}, err
		}
		item.Peer.Type = domain.PeerType(peerType)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return domain.TonTransactionPage{}, err
	}
	page := domain.TonTransactionPage{}
	if len(items) > query.Limit {
		items = items[:query.Limit]
		page.NextOffset = domain.EncodeStarsCursor(items[len(items)-1].ID)
	}
	page.Transactions = items
	if err := s.db.QueryRow(ctx, `SELECT balance_nanoton FROM ton_balances WHERE user_id=$1`, userID).Scan(&page.Balance); err != nil {
		return domain.TonTransactionPage{}, err
	}
	return page, nil
}

// TonTransactionsByIDs returns the user's TON ledger rows matching ids.
func (s *StarGiftLifecycleStore) TonTransactionsByIDs(ctx context.Context, userID int64, ids []int64) ([]domain.TonTransaction, error) {
	if userID <= 0 {
		return nil, domain.ErrStarGiftOwnerInvalid
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT id,user_id,COALESCE(peer_type,''),COALESCE(peer_id,0),COALESCE(gift_id,0),
amount_nanoton,date,reason,comment FROM ton_transactions WHERE user_id=$1 AND id = ANY($2)`, userID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := make(map[int64]domain.TonTransaction, len(ids))
	for rows.Next() {
		var item domain.TonTransaction
		var peerType string
		if err := rows.Scan(&item.ID, &item.UserID, &peerType, &item.Peer.ID, &item.GiftID, &item.Amount, &item.Date, &item.Reason, &item.Comment); err != nil {
			return nil, err
		}
		item.Peer.Type = domain.PeerType(peerType)
		byID[item.ID] = item
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]domain.TonTransaction, 0, len(byID))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		if txn, ok := byID[id]; ok {
			out = append(out, txn)
		}
	}
	return out, nil
}

// Channel Stars/TON ledgers are revenue projections owned by the channel. They
// never receive a starting grant and are deliberately separate from the actor
// administrator's personal balances.
func (s *StarGiftLifecycleStore) ChannelStarsBalance(ctx context.Context, channelID int64) (int64, error) {
	if channelID <= 0 {
		return 0, domain.ErrStarGiftOwnerInvalid
	}
	var balance int64
	err := s.db.QueryRow(ctx, `SELECT COALESCE((SELECT balance FROM channel_stars_balances WHERE channel_id=$1),0)`, channelID).Scan(&balance)
	return balance, err
}

func (s *StarGiftLifecycleStore) ChannelStarsOverallRevenue(ctx context.Context, channelID int64) (int64, error) {
	if channelID <= 0 {
		return 0, domain.ErrStarGiftOwnerInvalid
	}
	var revenue int64
	err := s.db.QueryRow(ctx, `SELECT COALESCE(sum(amount) FILTER (WHERE amount>0),0)
FROM channel_stars_transactions WHERE channel_id=$1`, channelID).Scan(&revenue)
	return revenue, err
}

func (s *StarGiftLifecycleStore) ChannelStarsTransactions(ctx context.Context, channelID int64, query domain.StarsTransactionQuery) (domain.StarsTransactionPage, error) {
	if channelID <= 0 {
		return domain.StarsTransactionPage{}, domain.ErrStarGiftOwnerInvalid
	}
	query, err := domain.NormalizeStarsTransactionQuery(query)
	if err != nil {
		return domain.StarsTransactionPage{}, err
	}
	where, order, args := starsTransactionQueryParts("channel_id", "amount", channelID, query)
	rows, err := s.db.Query(ctx, `SELECT id,COALESCE(peer_type,''),COALESCE(peer_id,0),amount,date,reason
FROM channel_stars_transactions WHERE `+where+` ORDER BY id `+order+` LIMIT $2`, args...)
	if err != nil {
		return domain.StarsTransactionPage{}, err
	}
	defer rows.Close()
	items := make([]domain.StarsTransaction, 0, query.Limit+1)
	for rows.Next() {
		var item domain.StarsTransaction
		var peerType string
		if err := rows.Scan(&item.ID, &peerType, &item.Peer.ID, &item.Amount, &item.Date, &item.Reason); err != nil {
			return domain.StarsTransactionPage{}, err
		}
		item.Peer.Type = domain.PeerType(peerType)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return domain.StarsTransactionPage{}, err
	}
	page := domain.StarsTransactionPage{}
	if len(items) > query.Limit {
		items = items[:query.Limit]
		page.NextOffset = domain.EncodeStarsCursor(items[len(items)-1].ID)
	}
	page.Transactions = items
	page.Balance, err = s.ChannelStarsBalance(ctx, channelID)
	return page, err
}

// ChannelStarsTransactionsByIDs returns the channel's matching Stars ledger rows.
func (s *StarGiftLifecycleStore) ChannelStarsTransactionsByIDs(ctx context.Context, channelID int64, ids []int64) ([]domain.StarsTransaction, error) {
	if channelID <= 0 {
		return nil, domain.ErrStarGiftOwnerInvalid
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT id,COALESCE(peer_type,''),COALESCE(peer_id,0),amount,date,reason
FROM channel_stars_transactions WHERE channel_id=$1 AND id = ANY($2)`, channelID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := make(map[int64]domain.StarsTransaction, len(ids))
	for rows.Next() {
		var item domain.StarsTransaction
		var peerType string
		if err := rows.Scan(&item.ID, &peerType, &item.Peer.ID, &item.Amount, &item.Date, &item.Reason); err != nil {
			return nil, err
		}
		item.Peer.Type = domain.PeerType(peerType)
		byID[item.ID] = item
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return transactionsInRequestOrder(ids, byID), nil
}

func (s *StarGiftLifecycleStore) ChannelTonBalance(ctx context.Context, channelID int64) (int64, error) {
	if channelID <= 0 {
		return 0, domain.ErrStarGiftOwnerInvalid
	}
	var balance int64
	err := s.db.QueryRow(ctx, `SELECT COALESCE((SELECT balance_nanoton FROM channel_ton_balances WHERE channel_id=$1),0)`, channelID).Scan(&balance)
	return balance, err
}

func (s *StarGiftLifecycleStore) ChannelTonOverallRevenue(ctx context.Context, channelID int64) (int64, error) {
	if channelID <= 0 {
		return 0, domain.ErrStarGiftOwnerInvalid
	}
	var revenue int64
	err := s.db.QueryRow(ctx, `SELECT COALESCE(sum(amount_nanoton) FILTER (WHERE amount_nanoton>0),0)
FROM channel_ton_transactions WHERE channel_id=$1`, channelID).Scan(&revenue)
	return revenue, err
}

func (s *StarGiftLifecycleStore) ChannelTonTransactions(ctx context.Context, channelID int64, query domain.StarsTransactionQuery) (domain.TonTransactionPage, error) {
	if channelID <= 0 {
		return domain.TonTransactionPage{}, domain.ErrStarGiftOwnerInvalid
	}
	query, err := domain.NormalizeStarsTransactionQuery(query)
	if err != nil {
		return domain.TonTransactionPage{}, err
	}
	where, order, args := starsTransactionQueryParts("channel_id", "amount_nanoton", channelID, query)
	rows, err := s.db.Query(ctx, `SELECT id,COALESCE(peer_type,''),COALESCE(peer_id,0),COALESCE(gift_id,0),amount_nanoton,date,reason
FROM channel_ton_transactions WHERE `+where+` ORDER BY id `+order+` LIMIT $2`, args...)
	if err != nil {
		return domain.TonTransactionPage{}, err
	}
	defer rows.Close()
	items := make([]domain.TonTransaction, 0, query.Limit+1)
	for rows.Next() {
		var item domain.TonTransaction
		var peerType string
		if err := rows.Scan(&item.ID, &peerType, &item.Peer.ID, &item.GiftID, &item.Amount, &item.Date, &item.Reason); err != nil {
			return domain.TonTransactionPage{}, err
		}
		item.Peer.Type = domain.PeerType(peerType)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return domain.TonTransactionPage{}, err
	}
	page := domain.TonTransactionPage{}
	if len(items) > query.Limit {
		items = items[:query.Limit]
		page.NextOffset = domain.EncodeStarsCursor(items[len(items)-1].ID)
	}
	page.Transactions = items
	page.Balance, err = s.ChannelTonBalance(ctx, channelID)
	return page, err
}

// ChannelTonTransactionsByIDs returns the channel's matching TON ledger rows.
func (s *StarGiftLifecycleStore) ChannelTonTransactionsByIDs(ctx context.Context, channelID int64, ids []int64) ([]domain.TonTransaction, error) {
	if channelID <= 0 {
		return nil, domain.ErrStarGiftOwnerInvalid
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT id,COALESCE(peer_type,''),COALESCE(peer_id,0),COALESCE(gift_id,0),amount_nanoton,date,reason
FROM channel_ton_transactions WHERE channel_id=$1 AND id = ANY($2)`, channelID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := make(map[int64]domain.TonTransaction, len(ids))
	for rows.Next() {
		var item domain.TonTransaction
		var peerType string
		if err := rows.Scan(&item.ID, &peerType, &item.Peer.ID, &item.GiftID, &item.Amount, &item.Date, &item.Reason); err != nil {
			return nil, err
		}
		item.Peer.Type = domain.PeerType(peerType)
		byID[item.ID] = item
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]domain.TonTransaction, 0, len(byID))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		if txn, ok := byID[id]; ok {
			out = append(out, txn)
		}
	}
	return out, nil
}

func transactionsInRequestOrder(ids []int64, byID map[int64]domain.StarsTransaction) []domain.StarsTransaction {
	out := make([]domain.StarsTransaction, 0, len(byID))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		if txn, ok := byID[id]; ok {
			out = append(out, txn)
		}
	}
	return out
}

// resolveEpochCommandKey scopes a caller supplied idempotency key to the
// current ownership epoch of a saved gift.
//
// Keys built from (actor, gift, recipient, form) repeat forever once the same
// collectible goes around a second time, because the payment form id embeds
// can_transfer_at, which is zeroed by every move and never re-armed. A repeated
// key is fatal twice over: the private message random id is derived from it, so
// the send is classified as a duplicate of the old card and the caller is told
// the gift moved while nothing happened; and star_gift_transfer_commands /
// star_gift_sales both key on it, so a real second transfer could not even be
// recorded.
//
// Every ownership move rewrites peer_star_gifts.gift_date and stores it as
// star_gift_transfer_commands.created_at, so the two tell us whether a key we
// already used belongs to this epoch (a retry, keep the key verbatim) or to an
// earlier one (a genuinely new transfer, disambiguate it).
func (s *StarGiftLifecycleStore) resolveEpochCommandKey(
	ctx context.Context,
	actorUserID int64,
	base string,
	saved domain.SavedStarGift,
) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" || saved.Date <= 0 || actorUserID <= 0 || s == nil || s.db == nil {
		return base, nil
	}
	var createdAt int
	err := s.db.QueryRow(ctx, `SELECT created_at FROM star_gift_transfer_commands
WHERE actor_user_id=$1 AND command_key=$2`, actorUserID, base).Scan(&createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return base, nil
	}
	if err != nil {
		return "", err
	}
	if createdAt == saved.Date {
		// Either the key is unused, or it belongs to this very epoch: retries
		// of an in-flight or finished operation must keep replaying.
		return base, nil
	}
	return base + ":e" + strconv.FormatInt(int64(saved.Date), 10), nil
}

func lifecycleCommandRandomID(parts ...any) int64 {
	sum := sha256.Sum256([]byte(fmt.Sprint(parts...)))
	id := int64(binary.LittleEndian.Uint64(sum[:8]) & 0x7fffffffffffffff)
	if id == 0 {
		return 1
	}
	return id
}

func validLifecyclePeer(peer domain.Peer) bool {
	return peer.ID > 0 && (peer.Type == domain.PeerTypeUser || peer.Type == domain.PeerTypeChannel)
}

func sortedUniqueInt64(values []int64) []int64 {
	out := append([]int64(nil), values...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

var _ store.StarGiftLifecycleStore = (*StarGiftLifecycleStore)(nil)

// WithStarGiftCrossCraftUsers enables cross-collection generation only for explicitly configured accounts.
func WithStarGiftCrossCraftUsers(ids []int64) StarGiftLifecycleOption {
	return func(s *StarGiftLifecycleStore) {
		s.crossCraftUsers = make(map[int64]bool, len(ids))
		for _, id := range ids {
			if id > 0 {
				s.crossCraftUsers[id] = true
			}
		}
	}
}

func ensureStarGiftConvertible(ctx context.Context, tx pgx.Tx, saved domain.SavedStarGift) error {
	if saved.ConvertStars <= 0 {
		return domain.ErrStarGiftNotConvertible
	}
	if saved.FromUserID > 0 {
		var isBot bool
		if err := tx.QueryRow(ctx, `SELECT sender.is_bot FROM users sender WHERE sender.id=$1`,
			saved.FromUserID).Scan(&isBot); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if isBot {
			return domain.ErrStarGiftNotConvertible
		}
	}
	return nil
}
