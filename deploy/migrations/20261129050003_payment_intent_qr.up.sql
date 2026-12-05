-- Some gateways (WeChat Pay Native, Alipay precreate) return only a payment
-- string the buyer must scan rather than a hosted redirect URL. The checkout
-- page renders qr_payload as a QR code when pay_url is empty.
ALTER TABLE public.payment_intents
    ADD COLUMN qr_payload TEXT NOT NULL DEFAULT '';
