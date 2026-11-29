-- Collectible username and +888 number auctions.
CREATE TABLE name_auctions (
    id                 BIGSERIAL   PRIMARY KEY,
    kind               TEXT        NOT NULL,
    name               TEXT        NOT NULL,
    min_bid_nanoton    BIGINT      NOT NULL DEFAULT 0,
    highest_bid_nanoton BIGINT     NOT NULL DEFAULT 0,
    highest_bidder     TEXT        NOT NULL DEFAULT '',
    owner_address      TEXT        NOT NULL DEFAULT '',
    ends_at            TIMESTAMPTZ NOT NULL,
    settled            BOOLEAN     NOT NULL DEFAULT FALSE,
    settled_at         TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- At most one live auction per name.
CREATE UNIQUE INDEX name_auctions_live_name_idx ON name_auctions (name) WHERE NOT settled;

CREATE TABLE name_auction_bids (
    id             BIGSERIAL   PRIMARY KEY,
    auction_id     BIGINT      NOT NULL REFERENCES name_auctions (id) ON DELETE CASCADE,
    bidder_address TEXT        NOT NULL,
    amount_nanoton BIGINT      NOT NULL,
    date           TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX name_auction_bids_auction_idx ON name_auction_bids (auction_id, id DESC);
