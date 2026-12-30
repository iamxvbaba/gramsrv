-- Supports gift-filtered resale unlisted_count/list reads and the unfiltered
-- payments.getUnlistedStarGifts id-descending walk without scanning burned or
-- exported collectibles.
CREATE INDEX IF NOT EXISTS unique_star_gifts_resale_active_idx
    ON public.unique_star_gifts (gift_id, id DESC)
    WHERE NOT burned AND owner_address = '';
CREATE INDEX IF NOT EXISTS unique_star_gifts_unlisted_order_idx
    ON public.unique_star_gifts (id DESC)
    WHERE NOT burned AND owner_address = '';
