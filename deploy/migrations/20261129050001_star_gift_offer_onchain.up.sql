-- Mark on-chain (Layer 234) gift offers so the expiry/refund workers never
-- credit an internal balance for an offer whose value moves on the chain.
ALTER TABLE public.star_gift_offers
    ADD COLUMN onchain BOOLEAN NOT NULL DEFAULT FALSE;
